package flow

import (
	"math"
	"slices"
	"time"
)

// Occur returns the moment when a clock on the wall shows minute m of a date for the first time.
// If the clock jumps over that time in spring, it is the moment of the jump.
func Occur(loc *time.Location, y int, mo time.Month, d, m int) time.Time {
	u := time.Date(y, mo, d, 0, m, 0, 0, time.UTC)
	best := time.Time{}
	offs := []int{}
	for _, h := range []int{-26, 0, 26} {
		_, o := u.Add(time.Duration(h) * time.Hour).In(loc).Zone()
		offs = append(offs, o)
	}
	for _, o := range offs {
		t := u.Add(-time.Duration(o) * time.Second).In(loc)
		if t.Hour()*60+t.Minute() == m && t.Day() == u.Day() && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	if !best.IsZero() {
		return best
	}
	lo, hi := u.Add(-40*time.Hour).Unix(), u.Add(40*time.Hour).Unix()
	_, before := time.Unix(lo, 0).In(loc).Zone()
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if _, o := time.Unix(mid, 0).In(loc).Zone(); o == before {
			lo = mid
		} else {
			hi = mid
		}
	}
	return time.Unix(hi, 0).In(loc)
}

// dayStart is the first moment of the local date of t.
func dayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return Occur(loc, y, m, d, 0)
}

// DayStart is the first moment of a local date, plus or minus some days.
func DayStart(t time.Time, loc *time.Location, plus int) time.Time {
	y, m, d := t.In(loc).Date()
	return Occur(loc, y, m, d+plus, 0)
}

// Sun calculates sunrise and sunset with the equations of the NOAA solar calculator, for the upper edge
// of the sun with usual refraction. ok is false on days when the sun does not cross the horizon; then up
// says whether it stays above it.
func Sun(y int, mo time.Month, d int, lat, lon float64) (rise, set time.Time, up, ok bool) {
	noon := time.Date(y, mo, d, 12, 0, 0, 0, time.UTC).Add(-time.Duration(lon * 4 * float64(time.Minute)))
	at := func(t time.Time, sign float64) (time.Time, float64) {
		decl, eq := solar(t)
		c := math.Cos(rad(90.833))/(math.Cos(rad(lat))*math.Cos(decl)) - math.Tan(rad(lat))*math.Tan(decl)
		if c < -1 || c > 1 {
			return time.Time{}, c
		}
		min := 720 - 4*(lon-sign*deg(math.Acos(c))) - eq
		return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC).Add(time.Duration(min * float64(time.Minute))), c
	}
	find := func(sign float64) (time.Time, float64) {
		t := noon
		for range 5 {
			n, c := at(t, sign)
			if n.IsZero() {
				return n, c
			}
			t = n
		}
		return t.Truncate(time.Second), 0
	}
	rise, c := find(-1)
	set, c2 := find(1)
	if rise.IsZero() || set.IsZero() {
		return time.Time{}, time.Time{}, c+c2 < 0, false
	}
	return rise, set, false, true
}

func rad(x float64) float64 { return x * math.Pi / 180 }
func deg(x float64) float64 { return x * 180 / math.Pi }

// solar returns the declination of the sun in radians and the equation of time in minutes.
func solar(t time.Time) (decl, eq float64) {
	j := (float64(t.Unix())/86400 + 2440587.5 - 2451545) / 36525
	l := math.Mod(280.46646+j*(36000.76983+j*.0003032), 360)
	m := 357.52911 + j*(35999.05029-.0001537*j)
	e := .016708634 - j*(.000042037+.0000001267*j)
	c := math.Sin(rad(m))*(1.914602-j*(.004817+.000014*j)) + math.Sin(rad(2*m))*(.019993-.000101*j) + math.Sin(rad(3*m))*.000289
	o := 125.04 - 1934.136*j
	app := l + c - .00569 - .00478*math.Sin(rad(o))
	ob := 23 + (26+(21.448-j*(46.815+j*(.00059-j*.001813)))/60)/60 + .00256*math.Cos(rad(o))
	decl = math.Asin(math.Sin(rad(ob)) * math.Sin(rad(app)))
	y := math.Pow(math.Tan(rad(ob/2)), 2)
	eq = 4 * deg(y*math.Sin(2*rad(l))-2*e*math.Sin(rad(m))+4*e*y*math.Sin(rad(m))*math.Cos(2*rad(l))-.5*y*y*math.Sin(4*rad(l))-1.25*e*e*math.Sin(2*rad(m)))
	return
}

// SunUp reports whether the sun is above the horizon.
func (h *Home) SunUp(t time.Time) bool {
	// the solar day that contains t
	u := t.UTC().Add(time.Duration(h.Lon * 4 * float64(time.Minute)))
	rise, set, up, ok := Sun(u.Year(), u.Month(), u.Day(), h.Lat, h.Lon)
	if !ok {
		return up
	}
	return !t.Before(rise) && t.Before(set)
}

// SunEvents returns the sunrises or sunsets, moved by some minutes, in (from, to].
func (h *Home) SunEvents(which string, offset int, from, to time.Time) []time.Time {
	out := []time.Time{}
	for d := from.UTC().AddDate(0, 0, -2); !d.After(to.AddDate(0, 0, 2)); d = d.AddDate(0, 0, 1) {
		rise, set, _, ok := Sun(d.Year(), d.Month(), d.Day(), h.Lat, h.Lon)
		if !ok {
			continue
		}
		t := rise
		if which == "sunset" {
			t = set
		}
		if t = t.Add(time.Duration(offset) * time.Minute); t.After(from) && !t.After(to) {
			out = append(out, t)
		}
	}
	return out
}

// Rate is the price of a kilowatt-hour in some hours.
type Rate struct {
	Name     string
	Days     string // every day, weekdays, weekend
	From, To int    // minutes of the day; To may be before From
	Price    float64
}

func (r Rate) covers(day time.Weekday, m int) bool {
	is := func(d time.Weekday) bool {
		end := d == time.Saturday || d == time.Sunday
		return r.Days == "" || r.Days == "every day" || r.Days == "weekend" && end || r.Days == "weekdays" && !end
	}
	if r.From < r.To {
		return is(day) && m >= r.From && m < r.To
	}
	return is(day) && m >= r.From || is((day+6)%7) && m < r.To
}

// Price is the price of a kilowatt-hour at a moment. The first rate that covers it counts.
func (h *Home) Price(t time.Time) float64 {
	t = t.In(h.Loc)
	for _, r := range h.Rates {
		if r.covers(t.Weekday(), t.Hour()*60+t.Minute()) {
			return r.Price
		}
	}
	return h.Base
}

// CheapHours returns the starts of the n cheapest hours of the local day of t, earlier ones first when prices are equal.
// A day has 23 or 25 hours when the clock changes.
func (h *Home) CheapHours(t time.Time, n int) []time.Time {
	from, to := dayStart(t, h.Loc), DayStart(t, h.Loc, 1)
	hs := []time.Time{}
	for x := from; x.Before(to); x = x.Add(time.Hour) {
		hs = append(hs, x)
	}
	slices.SortStableFunc(hs, func(a, b time.Time) int {
		pa, pb := h.Price(a), h.Price(b)
		if pa != pb {
			if pa < pb {
				return -1
			}
			return 1
		}
		return a.Compare(b)
	})
	hs = hs[:min(n, len(hs))]
	slices.SortFunc(hs, time.Time.Compare)
	return hs
}

// Cheap reports whether t lies in one of the n cheapest hours of its day.
func (h *Home) Cheap(t time.Time, n int) bool {
	for _, x := range h.CheapHours(t, n) {
		if !t.Before(x) && t.Before(x.Add(time.Hour)) {
			return true
		}
	}
	return false
}

func weekday(t time.Time) int { return (int(t.Weekday())+6)%7 + 1 }

func onDay(days []int, t time.Time) bool { return len(days) == 0 || slices.Contains(days, weekday(t)) }

// clockEvents returns when a wall clock shows a time in (from, to].
func (h *Home) clockEvents(m int, days []int, from, to time.Time) []time.Time {
	out := []time.Time{}
	for d := from.In(h.Loc).AddDate(0, 0, -1); !d.After(to.Add(48 * time.Hour)); d = d.AddDate(0, 0, 1) {
		if t := Occur(h.Loc, d.Year(), d.Month(), d.Day(), m); t.After(from) && !t.After(to) && onDay(days, t) {
			out = append(out, t)
		}
	}
	return slices.CompactFunc(out, time.Time.Equal)
}
