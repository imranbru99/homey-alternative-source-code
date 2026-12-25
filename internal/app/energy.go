package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/imranbru99/homey-alternative-source-code/internal/flow"
)

// used adds up the energy of the home between two hours. A main meter counts for the whole home; without one, the
// measured devices are added up.
func (s *service) used(ws, from, to int64) (wh, cost float64) {
	q := "SELECT COALESCE(SUM(e.wh),0) AS wh,COALESCE(SUM(e.cost),0) AS cost FROM energy e JOIN devices d ON d.id=e.device_id WHERE d.workspace_id=? AND e.hour>=? AND e.hour<?"
	if s.a.DB.Int("SELECT COUNT(*) FROM devices WHERE workspace_id=? AND kind='meter'", ws) > 0 {
		q += " AND d.kind='meter'"
	}
	r, _ := s.a.DB.One(q, ws, from, to)
	return num(r, "wh"), num(r, "cost")
}

func kwh(wh float64) string { return fmt.Sprintf("%.1f", wh/1000) }

func hourOf(t time.Time) int64 { return t.Unix() / 3600 }

func (s *service) energyDay(ws int64, h *flow.Home, day time.Time) (hours []Row, wh, cost float64) {
	from, to := flow.DayStart(day, h.Loc, 0), flow.DayStart(day, h.Loc, 1)
	top := 100.0
	lo, hi := 1e9, -1e9
	for x := from; x.Before(to); x = x.Add(time.Hour) {
		w, c := s.used(ws, hourOf(x), hourOf(x)+1)
		p := h.Price(x)
		lo, hi = min(lo, p), max(hi, p)
		top = max(top, w)
		wh, cost = wh+w, cost+c
		hours = append(hours, Row{"Text": x.In(h.Loc).Format("15:04"), "wh": w, "Kwh": fmt.Sprintf("%.2f", w/1000), "price": p, "Price": flow.Number(p * 100), "Now": time.Now().After(x) && time.Now().Before(x.Add(time.Hour)), "Cheap": h.Cheap(x, 5)})
	}
	for _, r := range hours {
		r["Height"] = fmt.Sprintf("%.1f", num(r, "wh")/top*100)
		r["Level"] = "mid"
		if hi > lo && num(r, "price") <= lo+(hi-lo)*.15 {
			r["Level"] = "low"
		} else if hi > lo && num(r, "price") >= hi-(hi-lo)*.15 {
			r["Level"] = "high"
		}
	}
	return
}

func (s *service) energyPages() {
	a := s.a
	a.Member("GET /app/energy", "viewer", func(c *ctx) error {
		h, _, err := readHome(a.DB, c.WSID())
		if err != nil {
			return err
		}
		now := time.Now()
		day := now
		if c.F("day") != "" {
			if day, err = s.dayOf(c.WSID(), c.F("day"), h); err != nil {
				return err
			}
		}
		hours, wh, cost := s.energyDay(c.WSID(), h, day)
		from, to := flow.DayStart(day, h.Loc, 0), flow.DayStart(day, h.Loc, 1)
		ds, err := a.DB.All("SELECT d.id,d.name,d.kind,SUM(e.wh) AS wh,SUM(e.cost) AS cost FROM energy e JOIN devices d ON d.id=e.device_id WHERE d.workspace_id=? AND e.hour>=? AND e.hour<? AND d.kind<>'meter' GROUP BY d.id ORDER BY wh DESC", c.WSID(), hourOf(from), hourOf(to))
		if err != nil {
			return err
		}
		known := 0.0
		for _, d := range ds {
			known += num(d, "wh")
			d["Kwh"], d["Cost"] = kwh(num(d, "wh")), fmt.Sprintf("%.2f", num(d, "cost"))
			d["Share"] = fmt.Sprintf("%.1f", num(d, "wh")/max(1, wh, known)*100)
		}
		// months, and this month against the same days of the last one
		months, top := []Row{}, 1.0
		t := now.In(h.Loc)
		month := func(back int) time.Time {
			return flow.Occur(h.Loc, t.Year(), t.Month()-time.Month(back), 1, 0)
		}
		for i := 12; i >= 0; i-- {
			w, x := s.used(c.WSID(), hourOf(month(i)), hourOf(month(i-1)))
			top = max(top, w)
			months = append(months, Row{"Text": month(i).Format("Jan"), "Long": month(i).Format("January 2006"), "wh": w, "Kwh": fmt.Sprintf("%.0f", w/1000), "Cost": fmt.Sprintf("%.2f", x), "Now": i == 0})
		}
		for _, m := range months {
			m["Height"] = fmt.Sprintf("%.1f", num(m, "wh")/top*100)
		}
		soFar := now.Sub(month(0))
		w0, c0 := s.used(c.WSID(), hourOf(month(0)), hourOf(now)+1)
		end := min(hourOf(month(1).Add(soFar)), hourOf(month(0)))
		w1, c1 := s.used(c.WSID(), hourOf(month(1)), end)
		change := ""
		if w1 > 0 {
			d := (w0/w1 - 1) * 100
			change = fmt.Sprintf("%.0f%% less than", -d)
			if d >= 0 {
				change = fmt.Sprintf("%.0f%% more than", d)
			}
		}
		rates, _ := a.DB.All("SELECT * FROM rates WHERE workspace_id=? ORDER BY from_time,id", c.WSID())
		cheap := []string{}
		for _, x := range h.CheapHours(now, 5) {
			cheap = append(cheap, x.In(h.Loc).Format("15:04"))
		}
		return c.Render("energy", Row{"Title": "Energy", "Hours": hours, "Kwh": kwh(wh), "Cost": fmt.Sprintf("%.2f", cost), "Currency": h.Currency, "Cents": cents(h.Currency), "Day": from.In(h.Loc).Format("2006-01-02"), "DayText": from.In(h.Loc).Format("Monday, 2 January"), "Prev": flow.DayStart(day, h.Loc, -1).Format("2006-01-02"), "Next": flow.DayStart(day, h.Loc, 1).Format("2006-01-02"), "HasNext": flow.DayStart(day, h.Loc, 1).Before(now), "Devices": ds, "Months": months, "SoFar": kwh(w0), "SoFarCost": fmt.Sprintf("%.2f", c0), "Before": kwh(w1), "BeforeCost": fmt.Sprintf("%.2f", c1), "Change": change, "Rates": rates, "Rate": priceText(h, now), "Cheap": cheap, "Meter": slices.ContainsFunc(catalog(h)["devices"].([]Row), func(r Row) bool { return r.S("kind") == "meter" }), "Any": top > 1})
	})
}
