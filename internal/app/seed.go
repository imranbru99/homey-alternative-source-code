package app

import (
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
	"github.com/imranbru99/homey-alternative-source-code/internal/platform"
)

// Seed fills the demo workspace. All people, places and values are invented.
func Seed(a *platform.App, ws, owner int64) error {
	s := &service{a: a, houses: map[int64]*house{}, bells: map[int64]chan struct{}{}}
	uid := func(role string) int64 { return a.DB.Int("SELECT id FROM users WHERE email=?", role+"@demo.test") }
	for role, share := range map[string]string{"owner": "name", "manager": "name", "editor": "count"} {
		if _, err := a.DB.Insert("presence", Row{"workspace_id": ws, "user_id": uid(role), "share": share, "home": 1}); err != nil {
			return err
		}
	}
	if err := s.makeHome(ws, owner, 9, true); err != nil {
		return err
	}
	id := map[string]int64{}
	ds, _ := a.DB.All("SELECT id,sim FROM devices WHERE workspace_id=?", ws)
	for _, d := range ds {
		id[d.S("sim")] = d.I("id")
	}
	now := platform.Now()
	// a flow with a past of its own
	hall, err := a.DB.One("SELECT * FROM flows WHERE workspace_id=? AND name='Hall light in the dark'", ws)
	if err != nil || hall == nil {
		return err
	}
	set := func(level, wait string) string {
		return toJSON(s.fillFlow(`{"when":[{"do":"device","dev":"@motion","prop":"motion","op":"is","val":{"n":1}}],"if":[{"do":"sun","sun":"down"}],"then":[{"do":"set","dev":"@hall","prop":"level","val":{"n":`+level+`}},{"do":"wait","secs":`+wait+`},{"do":"set","dev":"@hall","prop":"on","val":{"n":0}}]}`, id))
	}
	if _, err := a.DB.Run("DELETE FROM versions WHERE flow_id=?", hall.I("id")); err != nil {
		return err
	}
	for i, v := range []Row{
		{"doc": set("100", "120"), "note": "First version", "user_id": uid("editor"), "created_at": now - 12*86400},
		{"doc": set("40", "120"), "note": "Less bright at night", "user_id": uid("editor"), "created_at": now - 11*86400},
		{"doc": hall.S("doc"), "note": "Waits until the hall is empty, and not while we are away", "user_id": uid("manager"), "created_at": now - 10*86400},
	} {
		v["flow_id"], v["n"], v["name"] = hall.I("id"), i+1, hall.S("name")
		if _, err := a.DB.Insert("versions", v); err != nil {
			return err
		}
	}
	_, _ = a.DB.Run("UPDATE flows SET version=3 WHERE id=?", hall.I("id"))
	_, _ = a.DB.Run("UPDATE runs SET version=3 WHERE flow_id=?", hall.I("id"))
	// a draft that a language model might have written
	d := s.fillFlow(`{"when":[{"do":"device","dev":"@washer","prop":"power","op":"below","val":{"n":10},"gap":20,"for":5}],"if":[{"do":"device","dev":"@washer","prop":"on","op":"is","val":{"n":1}}],"then":[{"do":"say","text":"The washing is done."}]}`, id)
	f, err := a.DB.Insert("flows", Row{"workspace_id": ws, "name": "Tell us when the washing is done", "note": "Drafted from the sentence: tell everyone when the washing machine has finished", "doc": toJSON(d), "origin": "model", "unread": 1, "created_by": uid("editor"), "created_at": now - 7200, "updated_at": now - 7200})
	if err != nil {
		return err
	}
	if _, err = a.DB.Insert("versions", Row{"flow_id": f, "n": 1, "name": "Tell us when the washing is done", "doc": toJSON(d), "note": "Draft by the language model", "user_id": uid("editor"), "created_at": now - 7200}); err != nil {
		return err
	}
	if _, err = a.DB.Insert("guests", Row{"workspace_id": ws, "name": "Neighbour who waters the plants", "hash": platform.Hash(platform.Token(16)), "devices": toJSON([]int64{id["hall"], id["living"], id["outside"]}), "switch": 1, "until": now + 6*86400, "created_by": owner, "created_at": now - 86400}); err != nil {
		return err
	}
	if err := seedYear(a, ws, id); err != nil {
		return err
	}
	return seedPosts(a)
}

// seedYear makes up the energy of the months before the recorded days.
func seedYear(a *platform.App, ws int64, id map[string]int64) error {
	h, _, err := readHome(a.DB, ws)
	if err != nil {
		return err
	}
	t, err := a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	db := store{t}
	first := a.DB.Int("SELECT MIN(hour) FROM energy")
	year := flow.DayStart(time.Now(), h.Loc, -396).Unix() / 3600
	for n := year; n < first; n++ {
		at := time.Unix(n*3600, 0).In(h.Loc)
		cold := 1 - (float64(int(at.Month()+5)%12) / 11) // rough: most in winter
		if m := int(at.Month()); m >= 5 && m <= 9 {
			cold = 0
		} else {
			cold = .25 + .5*cold
		}
		use := map[string]float64{"fridge": 30, "heater": 0, "washer": 0}
		if out, _, _ := outing(at); !out && at.Hour() > 5 && at.Hour() < 23 {
			use["heater"] = 1500 * cold * (.5 + .5*chance("cold", n))
		}
		if d := at.Weekday(); (d == time.Monday || d == time.Wednesday || d == time.Saturday) && at.Hour() < 2 {
			use["washer"] = []float64{820, 60}[at.Hour()]
		}
		use["meter"] = 130 + 60*chance("rest", n) + use["fridge"] + use["heater"] + use["washer"]
		if at.Hour() >= 18 && at.Hour() < 23 {
			use["meter"] += 330 * (.7 + .6*chance("evening", n))
		}
		for k, wh := range use {
			if wh > 0 {
				if err := db.Run("INSERT INTO energy(device_id,hour,wh,cost) VALUES(?,?,?,?)", id[k], n, wh, wh/1000*h.Price(at)); err != nil {
					return err
				}
			}
		}
	}
	return t.Commit()
}

func seedPosts(a *platform.App) error {
	for _, p := range []Row{
		{"slug": "try-a-flow-on-yesterday", "title": "Try a flow on yesterday before you trust it with tonight", "summary": "Most mistakes in home automation show up on an ordinary day. So use one.", "created_at": platform.Now() - 5*86400, "body": "A flow for the hall light reads well on paper: when somebody moves, switch the light on, wait two minutes, switch it off. Then comes the evening on which somebody stands in the hall for five minutes and tries on shoes in the dark.\n\nYou can find that mistake without standing in the hall. Your home already knows how people moved through it yesterday. A replay takes those recorded movements and lets the new flow meet them, minute by minute, without touching a single lamp. If the light would have gone out while somebody was still moving, the line is there to read.\n\nPick two days, not one. Take a working day and a Sunday, because homes behave differently on them. Look first at how often the flow would have started. Three hundred starts a day is a sign that the starting card is too eager. Then look at the lines that say why it did not start. They are usually the surprising ones.\n\nA replay has limits, and it is worth knowing them. It knows what the sensors reported, not what they would have reported. If your flow switches a heater, the recorded thermometer does not get warmer. For such a flow, check when it would have switched, and leave the comfort to the first real evening.\n\nAfter that, switch the flow on and read the history once the next morning. Two minutes are enough. Most flows never need a second look."},
		{"slug": "two-limits-instead-of-one", "title": "Why a heater needs two limits", "summary": "A single temperature makes a heater nervous. A small gap calms it down.", "created_at": platform.Now() - 16*86400, "body": "Suppose a flow says: below 20 degrees the heater goes on, otherwise it goes off. At 19.9 degrees it switches on. A minute later the thermometer shows 20.0 and it switches off. Then 19.9 again. By midnight the relay has clicked a few hundred times, and relays have a limited number of clicks in them.\n\nThe cure is old and simple. Use two limits. Below 19.7 the heater goes on, above 20.3 it goes off, and in between nothing changes. Engineers call this hysteresis. You could also call it patience.\n\nHow wide should the gap be? For a room with radiators, half a degree to one degree works well. Nobody feels it. A gap smaller than the steps of your thermometer does nothing at all, so check how finely it measures.\n\nThe same idea helps in other places. A lamp that follows daylight flickers at dusk when a cloud passes. A fan in the bathroom that follows humidity hunts around its limit. Give each of them a gap, and the home becomes quiet."},
	} {
		if a.DB.Int("SELECT COUNT(*) FROM posts WHERE slug=?", p.S("slug")) > 0 {
			continue
		}
		if _, err := a.DB.Insert("posts", p); err != nil {
			return err
		}
	}
	return nil
}
