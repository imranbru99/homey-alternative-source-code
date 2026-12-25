package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/agent"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

const schema = `
CREATE TABLE IF NOT EXISTS homes(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, mode TEXT NOT NULL DEFAULT 'day', placed INTEGER NOT NULL DEFAULT 0, lat REAL NOT NULL DEFAULT 0, lon REAL NOT NULL DEFAULT 0, zone TEXT NOT NULL DEFAULT 'UTC', currency TEXT NOT NULL DEFAULT 'EUR', price REAL NOT NULL DEFAULT 0.3, clock INTEGER NOT NULL DEFAULT 0, sim INTEGER NOT NULL DEFAULT 0, cut_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS bridges(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, seen_at INTEGER NOT NULL DEFAULT 0, version TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS pairings(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, until INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS devices(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, room_id INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL, kind TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'virtual', sim TEXT NOT NULL DEFAULT '', bridge_id INTEGER REFERENCES bridges(id) ON DELETE CASCADE, ext TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT '{}', since TEXT NOT NULL DEFAULT '{}', metered INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_devices ON devices(workspace_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_devices ON devices(bridge_id,ext) WHERE bridge_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS found(id INTEGER PRIMARY KEY AUTOINCREMENT, bridge_id INTEGER NOT NULL REFERENCES bridges(id) ON DELETE CASCADE, ext TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, at INTEGER NOT NULL, UNIQUE(bridge_id,ext));
CREATE TABLE IF NOT EXISTS heard(bridge_id INTEGER NOT NULL REFERENCES bridges(id) ON DELETE CASCADE, ext TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(bridge_id,ext));
CREATE INDEX IF NOT EXISTS ix_heard ON heard(at);
CREATE TABLE IF NOT EXISTS commands(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, bridge_id INTEGER NOT NULL REFERENCES bridges(id) ON DELETE CASCADE, device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE, prop TEXT NOT NULL, val REAL NOT NULL, cause TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued', error TEXT NOT NULL DEFAULT '', until INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_commands ON commands(bridge_id,status);
CREATE TABLE IF NOT EXISTS flows(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', doc TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'off', why TEXT NOT NULL DEFAULT '', catch INTEGER NOT NULL DEFAULT 0, allow TEXT NOT NULL DEFAULT '[]', origin TEXT NOT NULL DEFAULT 'person', unread INTEGER NOT NULL DEFAULT 0, memory TEXT NOT NULL DEFAULT '{}', ran_at INTEGER NOT NULL DEFAULT 0, skip TEXT NOT NULL DEFAULT '', skip_at INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_flows ON flows(workspace_id);
CREATE TABLE IF NOT EXISTS versions(id INTEGER PRIMARY KEY AUTOINCREMENT, flow_id INTEGER NOT NULL REFERENCES flows(id) ON DELETE CASCADE, n INTEGER NOT NULL, name TEXT NOT NULL, doc TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(flow_id,n));
CREATE TABLE IF NOT EXISTS runs(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, flow_id INTEGER NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL, data TEXT NOT NULL DEFAULT '', cause TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', how TEXT NOT NULL DEFAULT '', began INTEGER NOT NULL, ended INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_runs ON runs(workspace_id,began);
CREATE INDEX IF NOT EXISTS ix_runs_flow ON runs(flow_id,id);
CREATE INDEX IF NOT EXISTS ix_runs_open ON runs(workspace_id) WHERE status='open';
CREATE TABLE IF NOT EXISTS steps(id INTEGER PRIMARY KEY AUTOINCREMENT, run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, at INTEGER NOT NULL, card TEXT NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS ix_steps ON steps(run_id);
CREATE TABLE IF NOT EXISTS moments(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, at INTEGER NOT NULL, kind TEXT NOT NULL, device_id INTEGER NOT NULL DEFAULT 0, prop TEXT NOT NULL DEFAULT '', val REAL NOT NULL DEFAULT 0, old REAL, flow_id INTEGER NOT NULL DEFAULT 0, run_id INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0, cause TEXT NOT NULL DEFAULT '{}', text TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS ix_moments ON moments(workspace_id,at);
CREATE INDEX IF NOT EXISTS ix_moments_dev ON moments(device_id,at);
CREATE TABLE IF NOT EXISTS presence(workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, share TEXT NOT NULL DEFAULT 'off', home INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(workspace_id,user_id), FOREIGN KEY(workspace_id,user_id) REFERENCES members(workspace_id,user_id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS guests(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, devices TEXT NOT NULL, switch INTEGER NOT NULL DEFAULT 0, until INTEGER NOT NULL, closed INTEGER NOT NULL DEFAULT 0, used_at INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS energy(device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE, hour INTEGER NOT NULL, wh REAL NOT NULL DEFAULT 0, cost REAL NOT NULL DEFAULT 0, PRIMARY KEY(device_id,hour));
`

type service struct {
	a      *platform.App
	bg     context.Context
	mu     sync.Mutex
	houses map[int64]*house
	bells  map[int64]chan struct{} // a bridge that waits for commands
}

// reader is a database or a transaction.
type reader interface {
	All(q string, args ...any) ([]Row, error)
	One(q string, args ...any) (Row, error)
	Int(q string, args ...any) int64
}

// store offers the same helpers inside a transaction.
type store struct{ tx *sql.Tx }

func (s store) All(q string, args ...any) ([]Row, error) {
	rows, err := s.tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := Row{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				r[c] = string(b)
			} else {
				r[c] = vals[i]
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s store) One(q string, args ...any) (Row, error) {
	rs, err := s.All(q, args...)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

func (s store) Int(q string, args ...any) int64 {
	var n sql.NullInt64
	if s.tx.QueryRow(q, args...).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

func (s store) Run(q string, args ...any) error { _, err := s.tx.Exec(q, args...); return err }

func (s store) Changed(q string, args ...any) (int64, error) {
	r, err := s.tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (s store) Insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := s.tx.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func num(r Row, k string) float64 {
	switch v := r[k].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	}
	return 0
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func fromJSON[T any](s string) T {
	var v T
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

func (s *service) model(ws Row) agent.Model {
	m := agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: s.a.Cfg.AllowPrivateNet}
	if ws.S("llm_base") != "" && ws.S("llm_model") != "" {
		m.Base, m.Name, m.Key = ws.S("llm_base"), ws.S("llm_model"), s.a.Open(ws.S("llm_key"))
	}
	return m
}

func decimal(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", "."), 64)
	return v, err == nil && v == v && v < 1e9 && v > -1e9
}

func wall(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}

// Setup creates the tables, registers every page and starts the background work.
func Setup(bg context.Context, a *platform.App) error { _, err := setup(bg, a); return err }

func setup(bg context.Context, a *platform.App) (*service, error) {
	if _, err := a.DB.Exec(schema); err != nil {
		return nil, err
	}
	s := &service{a: a, bg: bg, houses: map[int64]*house{}, bells: map[int64]chan struct{}{}}
	if err := s.modules(); err != nil {
		return nil, err
	}
	// a workspace gets its home with its first member, so that every page can rely on it
	if _, err := a.DB.Exec("INSERT OR IGNORE INTO homes(workspace_id) SELECT id FROM workspaces"); err != nil {
		return nil, err
	}
	if _, err := a.DB.Exec("CREATE TRIGGER IF NOT EXISTS new_home AFTER INSERT ON workspaces BEGIN INSERT OR IGNORE INTO homes(workspace_id) VALUES(new.id); END"); err != nil {
		return nil, err
	}
	s.homePages()
	s.flowPages()
	s.devicePages()
	s.linePages()
	s.energyPages()
	s.bridgePages()
	s.guestPages()
	s.draftPages()
	s.apiPages()
	a.Every(bg, time.Second, s.tick)
	a.Every(bg, time.Hour, s.prune)
	return s, nil
}

func (s *service) modules() error {
	touched := func(c *ctx, _ int64, _ bool) { s.forget(c.WSID()) }
	if err := s.a.AddResource(&platform.Resource{Key: "rooms", Title: "Rooms", Singular: "room", Icon: "layers", Write: "editor", Desc: "Rooms group the devices of the home.", Order: "floor,name", Saved: touched,
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "floor", Label: "Floor", Type: "text", List: true, Help: "For example 0 for the ground floor. Rooms are sorted by it."},
			{Name: "note", Label: "Note", Type: "textarea"},
		}}); err != nil {
		return err
	}
	return s.a.AddResource(&platform.Resource{Key: "rates", Title: "Tariff", Singular: "rate", Icon: "clock", Write: "manager", Desc: "What a kilowatt-hour costs at which time. The first rate in the list that covers a moment counts. Hours without a rate cost the basic price from Home settings.", Order: "from_time,id", Saved: touched,
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true, Help: "For example Night."},
			{Name: "days", Label: "Days", Type: "select", Options: []string{"every day", "weekdays", "weekend"}, Default: "every day", Required: true, List: true},
			{Name: "from_time", Label: "From", Type: "text", Required: true, List: true, Help: "Such as 22:00."},
			{Name: "to_time", Label: "To", Type: "text", Required: true, List: true, Help: "Such as 06:00. A night belongs to the day on which it begins."},
			{Name: "price", Label: "Price per kWh", Type: "text", Required: true, List: true, Help: "Such as 0.187, in the currency of the home."},
		},
		Check: func(_ *ctx, r Row) error {
			a, ok := wall(r.S("from_time"))
			b, ok2 := wall(r.S("to_time"))
			if !ok || !ok2 || a == b {
				return platform.UserError("Enter two different times such as 22:00 and 06:00.")
			}
			p, ok := decimal(r.S("price"))
			if !ok || p < -100 || p > 100 {
				return platform.UserError("Enter the price as a number such as 0.187.")
			}
			r["price"] = flowNumber(p)
			return nil
		}})
}

func flowNumber(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func (s *service) prune(context.Context) {
	ws, _ := s.a.DB.All("SELECT * FROM workspaces")
	for _, w := range ws {
		days := s.a.PlanOf(w).Limits["days"]
		if days < 1 {
			days = 366
		}
		cut := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
		_, _ = s.a.DB.Run("DELETE FROM moments WHERE workspace_id=? AND at<?", w.I("id"), cut)
		_, _ = s.a.DB.Run("DELETE FROM runs WHERE workspace_id=? AND began<? AND status<>'open'", w.I("id"), cut)
	}
	_, _ = s.a.DB.Run("DELETE FROM heard WHERE at<?", platform.Now()-2*86400)
	_, _ = s.a.DB.Run("DELETE FROM commands WHERE created_at<?", time.Now().Add(-72*time.Hour).UnixMilli())
	_, _ = s.a.DB.Run("DELETE FROM pairings WHERE until<?", platform.Now())
}

var errNoHome = errors.New("home is missing")

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
