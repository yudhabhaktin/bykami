package admin

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/bhaktiyudha/bykami/api/internal/booking"
)

// The owner's day calendar. It is a server-rendered timeline: one lane per
// room, bookings from the app, cached Google busy ranges, and the schedule's
// own breaks and closures. No JavaScript is involved — the console's CSP bans
// scripts outright — so every view is a plain GET with the date and view in
// query parameters.
const (
	bookingViewCalendar = "kalender"
	bookingViewList     = "daftar"
	// 60px per 30-minute slot, which is 2px per minute. A twelve-hour studio day
	// is 1440px inside a scrollable panel capped at 75vh on desktop.
	calendarPxPerMinute = 2
	calendarDefaultOpen = 540  // 09:00
	calendarDefaultShut = 1260 // 21:00
)

type weekDayLink struct {
	Weekday   string
	DayNumber string
	URL       string
	Selected  bool
	Today     bool
}

type hourLabel struct {
	TopPx int
	Label string
	Style template.CSS
}

type timelineBand struct {
	TopPx    int
	HeightPx int
	Label    string
	Style    template.CSS
}

type timelineBlock struct {
	TopPx     int
	HeightPx  int
	Label     string
	TimeRange string
	Detail    string
	Title     string
	AriaLabel string
	Style     template.CSS
}

type calendarEvent struct {
	ID           string
	TopPx        int
	HeightPx     int
	TimeRange    string
	Code         string
	Customer     string
	Package      string
	Backdrop     string
	Headcount    int
	ShowMeta     bool
	Compact      bool
	Tiny         bool
	Mirrored     bool
	Conflict     bool
	ConflictNote string
	Href         string
	AriaLabel    string
	Title        string
	Style        template.CSS

	// Layout-only fields used while building the room lane; not rendered.
	startMin int
	endMin   int
	col      int
	cols     int
}

type roomView struct {
	ID         string
	Name       string
	Code       string
	LegendName string
	Tone       int
	GroupKey   string
	GroupLabel string
	Events     []calendarEvent
	Closures   []timelineBlock
}

type agendaItem struct {
	Kind         string // booking, busy, closure, break
	Tone         int
	RoomCode     string
	RoomName     string
	GroupLabel   string
	Chips        string
	TimeRange    string
	Title        string
	Customer     string
	Package      string
	Meta         string
	Backdrop     string
	Headcount    int
	Conflict     bool
	ConflictNote string
	Href         string
	AriaLabel    string

	_sortFrom int
	_sortTo   int
}

type agendaGroup struct {
	TimeLabel string
	Items     []agendaItem
}

type calendarGroupView struct {
	Key       string
	Label     string
	Account   string
	LaneCount int
	Flex      template.CSS
	Rooms     []roomView
	Busy      []timelineBlock
}

type calendarView struct {
	Rooms          []roomView
	Groups         []calendarGroupView
	TimelineHeight int
	TimelineStart  string
	TimelineEnd    string
	HourLabels     []hourLabel
	Breaks         []timelineBand
	Closures       []timelineBand
	ShowNow        bool
	NowTopPx       int
	NowLabel       string
	NowStyle       template.CSS
	HasBookings    bool
	HasAgenda      bool
	Agenda         []agendaGroup
}

type calendarRoomMeta struct {
	code   string
	legend string
	tone   int
}

type calendarAccountMeta struct {
	key   string
	label string
	order int
}

// calendarHealthGroup is one shared Google calendar and the rooms linked to
// it. State is computed from the room sync rows: one failure makes the group
// gagal, a missing mapping makes it belum terhubung, and only a fully synced
// group is considered healthy.
type calendarHealthGroup struct {
	Key        string
	Label      string
	Account    string
	Calendar   string
	State      string
	StateLabel string
	Synced     string
	Error      string
	Healthy    bool
	Rooms      []calendarRow
}

type roomGroupInfo struct {
	Key     string
	Label   string
	Account string
	Order   int
}

// The two Google accounts that own calendars. Everything in these two groups
// shares that account's primary calendar; group order follows the owner's
// running order (booth first, studio second).
var knownCalendarAccounts = map[string]calendarAccountMeta{
	"boothbykami@gmail.com":      {key: "booth", label: "Booth", order: 0},
	"kamistudiobykami@gmail.com": {key: "studio", label: "Studio", order: 1},
}

var calendarLaneRanks = map[string]map[string]int{
	"booth":  {"photobox-vintage": 0, "photobox-maroon": 1, "photobox-lighting": 2},
	"studio": {"photobox-y2k": 0, "self-photo": 1},
}

func groupAccountAddress(res booking.Resource) string {
	if account := strings.TrimSpace(res.GoogleAccount); account != "" {
		return account
	}
	cal := strings.TrimSpace(res.GoogleCalendarID)
	if cal == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(cal), "@group.calendar.google.com") {
		return ""
	}
	return cal
}

func accountLabel(account string) string {
	account = strings.ToLower(strings.TrimSpace(account))
	if meta, ok := knownCalendarAccounts[account]; ok {
		return meta.label
	}
	if account == "" {
		return "Google Calendar"
	}
	local := account
	if i := strings.Index(local, "@"); i >= 0 {
		local = local[:i]
	}
	local = strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(local)
	words := strings.Fields(local)
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	if len(words) == 0 {
		return "Google Calendar"
	}
	return strings.Join(words, " ")
}

func resourceRoomGroup(res booking.Resource) roomGroupInfo {
	account := groupAccountAddress(res)
	cal := strings.TrimSpace(res.GoogleCalendarID)
	key := strings.ToLower(account)
	if key == "" && cal != "" {
		key = "calendar:" + strings.ToLower(cal)
	}
	if key == "" {
		return roomGroupInfo{Key: "unlinked", Label: "Belum terhubung", Order: 99}
	}
	if meta, ok := knownCalendarAccounts[strings.ToLower(account)]; ok {
		return roomGroupInfo{Key: meta.key, Label: meta.label, Account: account, Order: meta.order}
	}
	label := accountLabel(account)
	if account == "" {
		label = "Google Calendar"
	}
	display := account
	if display == "" {
		display = cal
	}
	return roomGroupInfo{Key: key, Label: label, Account: display, Order: 50}
}

// The five calendar-synced rooms get a fixed order, short code, and colour.
// Colour is never the only signal: every room header and event also carries
// its short code or name, and the legend is always rendered beside the grid.
// The swatches are 2–3% tints of the Studio palette; their text pairs are all
// above 7:1 contrast, and the solid stripes are decorative.
var knownCalendarRooms = map[string]calendarRoomMeta{
	"photobox-y2k":      {code: "Y2K", legend: "Y2K", tone: 0},
	"photobox-vintage":  {code: "VIN", legend: "Vintage", tone: 1},
	"photobox-maroon":   {code: "MAR", legend: "Maroon", tone: 2},
	"photobox-lighting": {code: "LGT", legend: "LIGHTING", tone: 3},
	"self-photo":        {code: "SPF", legend: "Self photo", tone: 4},
}

func normalizeBookingView(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case bookingViewList:
		return bookingViewList
	default:
		return bookingViewCalendar
	}
}

func requestBookingView(r *http.Request) string {
	if v := r.FormValue("view"); strings.TrimSpace(v) != "" {
		return normalizeBookingView(v)
	}
	return normalizeBookingView(r.URL.Query().Get("view"))
}

// bookingsURL builds a /bookings link. Room filter ids are optional and
// repeated `room=` query parameters; an empty list means all rooms. Order is
// preserved so links keep the Booth-before-Studio lane order.
func bookingsURL(dayISO, view string, rooms ...string) string {
	q := url.Values{}
	q.Set("day", dayISO)
	q.Set("view", normalizeBookingView(view))
	seen := map[string]bool{}
	for _, room := range rooms {
		room = strings.TrimSpace(room)
		if room == "" || seen[room] {
			continue
		}
		seen[room] = true
		q.Add("room", room)
	}
	return "/bookings?" + q.Encode()
}

func buildWeek(day time.Time, view string, now time.Time, rooms ...string) []weekDayLink {
	local := day.In(wib)
	offset := (int(local.Weekday()) + 6) % 7 // Monday first
	monday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, wib).AddDate(0, 0, -offset)
	labels := []string{"Sen", "Sel", "Rab", "Kam", "Jum", "Sab", "Min"}
	nowLocal := now.In(wib)
	week := make([]weekDayLink, 0, 7)
	for i := 0; i < 7; i++ {
		d := monday.AddDate(0, 0, i)
		iso := d.Format("2006-01-02")
		week = append(week, weekDayLink{
			Weekday:   labels[i],
			DayNumber: d.Format("2"),
			URL:       bookingsURL(iso, view, rooms...),
			Selected:  iso == local.Format("2006-01-02"),
			Today:     iso == nowLocal.Format("2006-01-02"),
		})
	}
	return week
}

// Room filter views: checkboxes grouped by the room's Google account so an
// operator can narrow the calendar to Booth, Studio, a single room, or any
// custom subset without JavaScript. The selection lives only in the URL.
type roomFilterOptionView struct {
	ID      string
	Name    string
	Code    string
	Tone    int
	Checked bool
}

type roomFilterGroupView struct {
	Key          string
	Label        string
	Account      string
	Rooms        []roomFilterOptionView
	PresetURL    string
	PresetActive bool
}

// selectedRooms resolves the repeated ?room= parameters against the active
// bookable rooms, in lane order. No room parameters (or nothing valid left, or
// every room selected) means all rooms and no filter. The returned ids are the
// explicit selection for keeping in links; nil when the filter is inactive.
func selectedRooms(r *http.Request, all []booking.Resource) (selected []booking.Resource, active bool, ids []string) {
	raw := r.URL.Query()["room"]
	if len(raw) == 0 {
		return append([]booking.Resource(nil), all...), false, nil
	}
	wanted := map[string]bool{}
	for _, id := range raw {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = true
		}
	}
	for _, res := range all {
		if wanted[res.ID] {
			selected = append(selected, res)
			ids = append(ids, res.ID)
		}
	}
	if len(selected) == 0 || len(selected) == len(all) {
		return append([]booking.Resource(nil), all...), false, nil
	}
	return selected, true, ids
}

func roomFilterSummary(all, selected []booking.Resource, active bool) string {
	if !active {
		return fmt.Sprintf("Semua ruang · %d", len(all))
	}
	if len(selected) > 0 {
		first := resourceRoomGroup(selected[0])
		same, totalInGroup := true, 0
		for _, res := range all {
			if resourceRoomGroup(res).Key == first.Key {
				totalInGroup++
			}
		}
		for _, res := range selected {
			if resourceRoomGroup(res).Key != first.Key {
				same = false
				break
			}
		}
		if same && len(selected) == totalInGroup && first.Label != "" {
			return fmt.Sprintf("%s · %d ruang", first.Label, len(selected))
		}
	}
	return fmt.Sprintf("%d dari %d ruang", len(selected), len(all))
}

func buildRoomFilterGroups(all []booking.Resource, selected map[string]bool, active bool, dayISO, view string) []roomFilterGroupView {
	var groups []roomFilterGroupView
	idx := map[string]int{}
	groupIDs := map[string][]string{}
	checkedByGroup := map[string]int{}
	for _, res := range all {
		group := resourceRoomGroup(res)
		gi, ok := idx[group.Key]
		if !ok {
			gi = len(groups)
			idx[group.Key] = gi
			groups = append(groups, roomFilterGroupView{Key: group.Key, Label: group.Label, Account: group.Account})
		}
		code, tone := roomShortCode(res.Name, res.ID), 0
		if meta, known := knownCalendarRooms[res.ID]; known {
			code, tone = meta.code, meta.tone
		}
		checked := selected[res.ID]
		if checked {
			checkedByGroup[group.Key]++
		}
		groups[gi].Rooms = append(groups[gi].Rooms, roomFilterOptionView{
			ID: res.ID, Name: res.Name, Code: code, Tone: tone, Checked: checked,
		})
		groupIDs[group.Key] = append(groupIDs[group.Key], res.ID)
	}
	for i := range groups {
		groups[i].PresetURL = bookingsURL(dayISO, view, groupIDs[groups[i].Key]...)
		groups[i].PresetActive = active && checkedByGroup[groups[i].Key] == len(groups[i].Rooms)
	}
	return groups
}

func laneRankFor(res booking.Resource, groupKey string) int {
	if ranks, ok := calendarLaneRanks[groupKey]; ok {
		if n, ok := ranks[res.ID]; ok {
			return n
		}
	}
	if meta, ok := knownCalendarRooms[res.ID]; ok {
		return 100 + meta.tone
	}
	return 1000
}

func sortedCalendarRooms(resources []booking.Resource) []booking.Resource {
	out := append([]booking.Resource(nil), resources...)
	sort.SliceStable(out, func(i, j int) bool {
		gi, gj := resourceRoomGroup(out[i]), resourceRoomGroup(out[j])
		if gi.Order != gj.Order {
			return gi.Order < gj.Order
		}
		if gi.Key != gj.Key {
			return gi.Key < gj.Key
		}
		rI, rJ := laneRankFor(out[i], gi.Key), laneRankFor(out[j], gj.Key)
		if rI != rJ {
			return rI < rJ
		}
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func roomShortCode(name, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
			if b.Len() == 3 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return strings.ToUpper(fallback)
	}
	return b.String()
}

func clockFromMinutes(m int) string {
	if m < 0 {
		m = 0
	}
	return fmt.Sprintf("%02d:%02d", (m/60)%24, m%60)
}

func clockSpan(from, to int) string {
	return clockFromMinutes(from) + "–" + clockFromMinutes(to)
}

func minutesFrom(base, at time.Time) int {
	return int(at.Sub(base) / time.Minute)
}

type minuteSpan struct {
	start int
	end   int
}

func clipSpan(sp minuteSpan, lo, hi int) (minuteSpan, bool) {
	if sp.end <= sp.start || hi <= lo {
		return minuteSpan{}, false
	}
	if sp.start < lo {
		sp.start = lo
	}
	if sp.end > hi {
		sp.end = hi
	}
	if sp.end <= sp.start {
		return minuteSpan{}, false
	}
	return sp, true
}

func mergeSpans(in []minuteSpan) []minuteSpan {
	valid := make([]minuteSpan, 0, len(in))
	for _, sp := range in {
		if sp.end > sp.start {
			valid = append(valid, sp)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].start != valid[j].start {
			return valid[i].start < valid[j].start
		}
		return valid[i].end < valid[j].end
	})
	out := []minuteSpan{valid[0]}
	for _, sp := range valid[1:] {
		last := &out[len(out)-1]
		if sp.start <= last.end {
			if sp.end > last.end {
				last.end = sp.end
			}
			continue
		}
		out = append(out, sp)
	}
	return out
}

// subtractSpans removes every cut from the base ranges and merges what is
// left. Used for the faint Google busy layer: a booking already represented on
// its room lane, or a known break/blackout, must not also print as a second
// "Sibuk" block on top of it.
func subtractSpans(base, cuts []minuteSpan) []minuteSpan {
	base = mergeSpans(base)
	cuts = mergeSpans(cuts)
	var out []minuteSpan
	for _, b := range base {
		pieces := []minuteSpan{b}
		for _, c := range cuts {
			var next []minuteSpan
			for _, p := range pieces {
				if c.end <= p.start || c.start >= p.end {
					next = append(next, p)
					continue
				}
				if c.start > p.start {
					next = append(next, minuteSpan{start: p.start, end: c.start})
				}
				if c.end < p.end {
					next = append(next, minuteSpan{start: c.end, end: p.end})
				}
			}
			pieces = next
			if len(pieces) == 0 {
				break
			}
		}
		out = append(out, pieces...)
	}
	return mergeSpans(out)
}

func spansOverlap(aStart, aEnd, bStart, bEnd int) bool {
	return aStart < bEnd && bStart < aEnd
}

func overlapsAny(sp minuteSpan, cuts []minuteSpan) bool {
	for _, c := range cuts {
		if spansOverlap(sp.start, sp.end, c.start, c.end) {
			return true
		}
	}
	return false
}

func serviceOccupancy(s booking.Service, fallback time.Duration) int {
	total := s.DurationMinutes + s.BufferMinutes
	if total <= 0 {
		total = int(fallback / time.Minute)
	}
	if total <= 0 {
		total = 30
	}
	slots := (total + 29) / 30
	if slots < 1 {
		slots = 1
	}
	return slots * 30
}

func positionStyle(top, height int) template.CSS {
	return template.CSS(fmt.Sprintf("top:%dpx;height:%dpx", top, height))
}

func eventStyle(top, height, col, cols int) template.CSS {
	if cols <= 1 {
		return template.CSS(fmt.Sprintf("top:%dpx;height:%dpx;left:4px;right:4px", top, height))
	}
	left := float64(col) / float64(cols)
	width := 1 / float64(cols)
	return template.CSS(fmt.Sprintf(
		"top:%dpx;height:%dpx;left:calc(4px + (100%% - 8px) * %.4f);width:calc((100%% - 8px) * %.4f - 2px)",
		top, height, left, width))
}

// buildCalendarDay lays the schedule, confirmed bookings, and cached Google
// busy ranges out on the day grid. The same structure feeds the mobile agenda
// so both views show one set of facts.
func buildCalendarDay(
	day, now time.Time,
	resources []booking.Resource,
	services map[string]booking.Service,
	all []booking.Booking,
	sched booking.DayTimeline,
	busy []booking.CalendarBusyRange,
) calendarView {
	local := day.In(wib)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, wib)
	open, shut := sched.OpensAt, sched.ClosesAt
	if open < 0 || shut > 1440 || shut <= open {
		open, shut = calendarDefaultOpen, calendarDefaultShut
	}
	cal := calendarView{
		TimelineHeight: (shut - open) * calendarPxPerMinute,
		TimelineStart:  clockFromMinutes(open),
		TimelineEnd:    clockFromMinutes(shut),
	}
	for m := open; m < shut; m += 60 {
		top := (m - open) * calendarPxPerMinute
		cal.HourLabels = append(cal.HourLabels, hourLabel{TopPx: top, Label: clockFromMinutes(m), Style: template.CSS(fmt.Sprintf("top:%dpx", top))})
	}

	rooms := make([]roomView, 0, len(resources))
	roomGroups := make([]roomGroupInfo, 0, len(resources))
	roomByID := make(map[string]int, len(resources))
	usedTones := map[int]bool{}
	sorted := sortedCalendarRooms(resources)
	for _, res := range sorted {
		meta, known := knownCalendarRooms[res.ID]
		tone := 0
		code, legend := "", res.Name
		if known {
			tone, code, legend = meta.tone, meta.code, meta.legend
			usedTones[tone] = true
		} else {
			for t := 0; t < 5; t++ {
				if !usedTones[t] {
					tone = t
					break
				}
			}
			usedTones[tone] = true
			code = roomShortCode(res.Name, res.ID)
		}
		group := resourceRoomGroup(res)
		rooms = append(rooms, roomView{
			ID: res.ID, Name: res.Name, Code: code, LegendName: legend, Tone: tone,
			GroupKey: group.Key, GroupLabel: group.Label,
		})
		roomGroups = append(roomGroups, group)
		roomByID[res.ID] = len(rooms) - 1
	}
	if len(rooms) == 0 {
		return cal
	}

	// Contiguous calendar groups in lane order. Each group renders one shared
	// header and one hatched Google busy layer across all of its lanes.
	type groupPlan struct {
		meta    roomGroupInfo
		roomIdx []int
	}
	var plans []groupPlan
	planByKey := map[string]int{}
	for idx, group := range roomGroups {
		pi, ok := planByKey[group.Key]
		if !ok {
			pi = len(plans)
			planByKey[group.Key] = pi
			plans = append(plans, groupPlan{meta: group})
		}
		plans[pi].roomIdx = append(plans[pi].roomIdx, idx)
	}

	// Schedule layer: breaks span every room; whole-studio closures are drawn
	// once across the lane field, room-specific closures only in that lane.
	var breakSpans []minuteSpan
	type agendaSeed struct {
		kind       string
		roomIndex  int
		from, to   int
		timeRange  string
		label      string
		roomCode   string
		roomName   string
		groupLabel string
		chips      string
	}
	var seeds []agendaSeed
	for _, br := range sched.Breaks {
		sp, ok := clipSpan(minuteSpan{minutesFrom(base, br.StartsAt), minutesFrom(base, br.EndsAt)}, open, shut)
		if !ok {
			continue
		}
		breakSpans = append(breakSpans, sp)
		label := strings.TrimSpace(br.Reason)
		if label == "" {
			label = "Istirahat"
		}
		cal.Breaks = append(cal.Breaks, timelineBand{
			TopPx:    (sp.start - open) * calendarPxPerMinute,
			HeightPx: (sp.end - sp.start) * calendarPxPerMinute,
			Label:    label,
			Style:    positionStyle((sp.start-open)*calendarPxPerMinute, (sp.end-sp.start)*calendarPxPerMinute),
		})
		seeds = append(seeds, agendaSeed{
			kind: "break", roomIndex: -1, from: sp.start, to: sp.end,
			timeRange: clockSpan(sp.start, sp.end), label: label,
			roomName: "Semua ruang",
		})
	}
	closureCutsByRoom := make([][]minuteSpan, len(rooms))
	var allClosureSpans []minuteSpan
	for _, cl := range sched.Closures {
		sp, ok := clipSpan(minuteSpan{minutesFrom(base, cl.StartsAt), minutesFrom(base, cl.EndsAt)}, open, shut)
		if !ok {
			continue
		}
		reason := strings.TrimSpace(cl.Reason)
		label := "Tutup"
		if reason != "" {
			label += " · " + reason
		}
		timeRange := clockSpan(sp.start, sp.end)
		if strings.TrimSpace(cl.ResourceID) == "" {
			allClosureSpans = append(allClosureSpans, sp)
			for i := range rooms {
				closureCutsByRoom[i] = append(closureCutsByRoom[i], sp)
			}
			cal.Closures = append(cal.Closures, timelineBand{
				TopPx:    (sp.start - open) * calendarPxPerMinute,
				HeightPx: (sp.end - sp.start) * calendarPxPerMinute,
				Label:    label,
				Style:    positionStyle((sp.start-open)*calendarPxPerMinute, (sp.end-sp.start)*calendarPxPerMinute),
			})
			seeds = append(seeds, agendaSeed{
				kind: "closure", roomIndex: -1, from: sp.start, to: sp.end,
				timeRange: timeRange, label: label, roomName: "Semua ruang",
			})
			continue
		}
		idx, ok := roomByID[cl.ResourceID]
		if !ok {
			continue
		}
		closureCutsByRoom[idx] = append(closureCutsByRoom[idx], sp)
		rooms[idx].Closures = append(rooms[idx].Closures, timelineBlock{
			TopPx:     (sp.start - open) * calendarPxPerMinute,
			HeightPx:  (sp.end - sp.start) * calendarPxPerMinute,
			Label:     label,
			TimeRange: timeRange,
			Detail:    "Tutup",
			Title:     label + ", " + rooms[idx].Name + ", " + timeRange + " WIB",
			AriaLabel: label + ", " + rooms[idx].Name + ", " + timeRange + " WIB",
			Style:     positionStyle((sp.start-open)*calendarPxPerMinute, (sp.end-sp.start)*calendarPxPerMinute),
		})
		seeds = append(seeds, agendaSeed{
			kind: "closure", roomIndex: idx, from: sp.start, to: sp.end,
			timeRange: timeRange, label: label, roomCode: rooms[idx].Code, roomName: rooms[idx].Name,
		})
	}

	// Group confirmed bookings by room. Cancelled bookings stay in the list
	// view so an operator can see that a slot was freed, but not on the
	// occupancy grid.
	byRoom := make([][]booking.Booking, len(rooms))
	for _, b := range all {
		if b.Status != "confirmed" {
			continue
		}
		idx, ok := roomByID[b.ResourceID]
		if !ok {
			continue
		}
		byRoom[idx] = append(byRoom[idx], b)
	}

	rawBusyByRoom := make([][]minuteSpan, len(rooms))
	for _, br := range busy {
		idx, ok := roomByID[br.ResourceID]
		if !ok {
			continue
		}
		sp, ok := clipSpan(minuteSpan{minutesFrom(base, br.StartsAt), minutesFrom(base, br.EndsAt)}, open, shut)
		if ok {
			rawBusyByRoom[idx] = append(rawBusyByRoom[idx], sp)
		}
	}
	for idx := range rooms {
		room := &rooms[idx]
		list := byRoom[idx]
		sort.SliceStable(list, func(i, j int) bool {
			if !list[i].StartsAt.Equal(list[j].StartsAt) {
				return list[i].StartsAt.Before(list[j].StartsAt)
			}
			return list[i].ID < list[j].ID
		})
		occupancyCuts := make([]minuteSpan, 0, len(list))
		closureCuts := closureCutsByRoom[idx]
		events := make([]calendarEvent, 0, len(list))
		for _, b := range list {
			svc := services[b.ServiceID]
			packageName := svc.Name
			if packageName == "" {
				packageName = "Paket"
			}
			occ := serviceOccupancy(svc, b.EndsAt.Sub(b.StartsAt))
			occSpan, occOK := clipSpan(minuteSpan{
				start: minutesFrom(base, b.StartsAt),
				end:   minutesFrom(base, b.StartsAt) + occ,
			}, open, shut)
			if occOK {
				occupancyCuts = append(occupancyCuts, occSpan)
			}
			sess := minuteSpan{
				start: minutesFrom(base, b.StartsAt),
				end:   minutesFrom(base, b.EndsAt),
			}
			if sess.end <= sess.start {
				sess.end = sess.start + 10
			}
			sp, ok := clipSpan(sess, open, shut)
			if !ok {
				continue
			}
			// Proportional height: a 10-minute session is 20px, a 20-minute
			// session 40px. Short events get a single-line compact chip instead
			// of an inflated block that would collide with the next slot.
			height := (sp.end - sp.start) * calendarPxPerMinute
			startClock, endClock := minutesFrom(base, b.StartsAt), minutesFrom(base, b.EndsAt)
			timeRange := clockSpan(startClock, endClock)
			conflict := overlapsAny(sp, closureCuts)
			parts := []string{timeRange + " WIB", room.Name, b.Name, packageName}
			if b.Headcount > 0 {
				parts = append(parts, fmt.Sprintf("%d orang", b.Headcount))
			}
			if b.Backdrop != "" {
				parts = append(parts, "latar "+b.Backdrop)
			}
			if conflict {
				parts = append(parts, "bentrok jadwal")
			}
			aria := strings.Join(parts, ", ")
			events = append(events, calendarEvent{
				ID:        b.ID,
				TopPx:     (sp.start - open) * calendarPxPerMinute,
				HeightPx:  height,
				TimeRange: timeRange,
				Code:      room.Code,
				Customer:  b.Name,
				Package:   packageName,
				Backdrop:  b.Backdrop,
				Headcount: b.Headcount,
				ShowMeta:  height >= 72,
				Compact:   height < 44,
				Tiny:      height < 16,
				Mirrored:  b.GCalEventID != "",
				Conflict:  conflict,
				Href:      bookingsURL(local.Format("2006-01-02"), bookingViewList) + "#booking-" + b.ID,
				AriaLabel: aria,
				Title:     aria,
				Style:     positionStyle((sp.start-open)*calendarPxPerMinute, height),
				startMin:  sp.start,
				endMin:    sp.end,
				cols:      1,
			})
		}
		cal.HasBookings = cal.HasBookings || len(events) > 0
		// Overlapping confirmed bookings in one room shouldn't happen because
		// booking_slots enforces it, but if old or hand-edited data has them,
		// place them side by side and mark the conflict rather than hiding one.
		for i := 0; i < len(events); {
			j := i + 1
			groupEnd := events[i].endMin
			for j < len(events) && events[j].startMin < groupEnd {
				if events[j].endMin > groupEnd {
					groupEnd = events[j].endMin
				}
				j++
			}
			if j-i > 1 {
				colEnds := []int{}
				for k := i; k < j; k++ {
					placed := -1
					for c := range colEnds {
						if colEnds[c] <= events[k].startMin {
							colEnds[c] = events[k].endMin
							placed = c
							break
						}
					}
					if placed < 0 {
						placed = len(colEnds)
						colEnds = append(colEnds, events[k].endMin)
					}
					events[k].col = placed
				}
				cols := len(colEnds)
				for k := i; k < j; k++ {
					events[k].cols = cols
					events[k].Conflict = true
					events[k].Style = eventStyle(events[k].TopPx, events[k].HeightPx, events[k].col, events[k].cols)
				}
			}
			i = j
		}
		room.Events = events

	}

	// Shared-calendar Google busy: the worker caches only manual owner blocks
	// (it drops every app-mirrored booking event by id), so a group's cached
	// ranges already mean "busy for every room on this account". Merge them once
	// across the group's lanes and draw a single band; bookings are drawn in
	// their own lanes, and a manual block overlapping one shows as a conflict
	// instead of being subtracted away. Breaks and whole-studio closures still
	// hide busy inside their own bands.
	rawBusyByGroup := map[string][]minuteSpan{}
	for idx := range rooms {
		key := rooms[idx].GroupKey
		rawBusyByGroup[key] = append(rawBusyByGroup[key], rawBusyByRoom[idx]...)
	}
	groupBusySpans := map[string][]minuteSpan{}
	groups := make([]calendarGroupView, 0, len(plans))
	for _, plan := range plans {
		g := calendarGroupView{
			Key:       plan.meta.Key,
			Label:     plan.meta.Label,
			Account:   plan.meta.Account,
			LaneCount: len(plan.roomIdx),
			Flex:      template.CSS(fmt.Sprintf("flex:%d 1 0", len(plan.roomIdx))),
		}
		cuts := make([]minuteSpan, 0, len(breakSpans)+len(allClosureSpans))
		cuts = append(cuts, breakSpans...)
		cuts = append(cuts, allClosureSpans...)
		codes := make([]string, 0, len(plan.roomIdx))
		for _, idx := range plan.roomIdx {
			codes = append(codes, rooms[idx].Code)
		}
		for _, sp := range subtractSpans(rawBusyByGroup[g.Key], cuts) {
			height := (sp.end - sp.start) * calendarPxPerMinute
			if height < 6 {
				height = 6
			}
			timeRange := clockSpan(sp.start, sp.end)
			label := "Sibuk · Google"
			if g.Label != "" {
				label += " · " + g.Label
			}
			aria := "Sibuk · Google · " + g.Label + ", semua ruang " + strings.Join(codes, ", ") + ", " + timeRange + " WIB"
			g.Busy = append(g.Busy, timelineBlock{
				TopPx:     (sp.start - open) * calendarPxPerMinute,
				HeightPx:  height,
				Label:     label,
				TimeRange: timeRange,
				Title:     aria,
				AriaLabel: aria,
				Style:     positionStyle((sp.start-open)*calendarPxPerMinute, height),
			})
			groupBusySpans[g.Key] = append(groupBusySpans[g.Key], sp)
			code := strings.ToUpper(g.Label)
			if code == "" {
				code = "GOOGLE"
			}
			seeds = append(seeds, agendaSeed{
				kind: "busy", roomIndex: -1, from: sp.start, to: sp.end,
				timeRange: timeRange, label: "Sibuk · Google",
				roomCode: code, roomName: g.Label, groupLabel: g.Label,
				chips: strings.Join(codes, " · "),
			})
		}
		for _, idx := range plan.roomIdx {
			g.Rooms = append(g.Rooms, rooms[idx])
		}
		groups = append(groups, g)
	}
	// A booking that overlaps account-level Google busy time is a conflict,
	// not a reason to hide either block: outline the card and say so.
	for idx := range rooms {
		spans := groupBusySpans[rooms[idx].GroupKey]
		if len(spans) == 0 {
			continue
		}
		for ei := range rooms[idx].Events {
			ev := &rooms[idx].Events[ei]
			if overlapsAny(minuteSpan{ev.startMin, ev.endMin}, spans) {
				if !ev.Conflict {
					ev.Conflict = true
					ev.ConflictNote = "Bentrok Google"
				}
				if !strings.Contains(ev.AriaLabel, "bentrok google") {
					ev.AriaLabel += ", bentrok google"
					ev.Title = ev.AriaLabel
				}
			}
		}
	}
	cal.Groups = groups
	cal.Rooms = rooms

	// Agenda: chronological all-room cards for the narrow layout. A room
	// booking's own entry is added from the room list; schedule seeds cover
	// breaks, closures and busy blocks.
	items := make([]agendaItem, 0, 16)
	for _, b := range all {
		if b.Status != "confirmed" {
			continue
		}
		idx, ok := roomByID[b.ResourceID]
		if !ok {
			continue
		}
		var found *calendarEvent
		for i := range cal.Rooms[idx].Events {
			if cal.Rooms[idx].Events[i].ID == b.ID {
				found = &cal.Rooms[idx].Events[i]
				break
			}
		}
		if found == nil {
			continue
		}
		ev := *found
		meta := ""
		if ev.Package != "" {
			meta = ev.Package
			if ev.Headcount > 0 {
				meta += fmt.Sprintf(" · %d org", ev.Headcount)
			}
		}
		items = append(items, agendaItem{
			Kind: "booking", Tone: cal.Rooms[idx].Tone,
			RoomCode: cal.Rooms[idx].Code, RoomName: cal.Rooms[idx].Name,
			GroupLabel: cal.Rooms[idx].GroupLabel,
			TimeRange:  ev.TimeRange, Title: ev.Customer, Customer: ev.Customer,
			Package: ev.Package, Meta: meta, Backdrop: ev.Backdrop,
			Headcount: ev.Headcount, Conflict: ev.Conflict, ConflictNote: ev.ConflictNote,
			Href: ev.Href, AriaLabel: ev.AriaLabel, _sortFrom: ev.startMin,
		})
	}
	for _, sd := range seeds {
		item := agendaItem{
			Kind: sd.kind, TimeRange: sd.timeRange, Title: sd.label,
			RoomName: sd.roomName, RoomCode: sd.roomCode,
			AriaLabel: sd.label + ", " + sd.roomName + ", " + sd.timeRange + " WIB",
			_sortFrom: sd.from, _sortTo: sd.to,
		}
		if sd.kind == "busy" {
			item.Title = "Sibuk · Google"
		}
		if sd.kind == "closure" {
			item.Title = sd.label
		}
		if sd.roomIndex >= 0 && sd.roomIndex < len(cal.Rooms) {
			item.Tone = cal.Rooms[sd.roomIndex].Tone
			item.GroupLabel = cal.Rooms[sd.roomIndex].GroupLabel
		}
		if sd.kind == "busy" {
			item.GroupLabel = sd.groupLabel
			item.Chips = sd.chips
			item.AriaLabel = "Sibuk · Google · " + sd.roomName + ", semua ruang " + strings.ReplaceAll(sd.chips, " · ", ", ") + ", " + sd.timeRange + " WIB"
		}
		items = append(items, item)
	}
	// Group by starting clock time. Sort ties bookings before closures? A
	// closure should lead a time block because it explains why the room is
	// closed; then breaks, then bookings, then Google busy.
	priority := map[string]int{"closure": 0, "break": 1, "booking": 2, "busy": 3}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i]._sortFrom != items[j]._sortFrom {
			return items[i]._sortFrom < items[j]._sortFrom
		}
		if priority[items[i].Kind] != priority[items[j].Kind] {
			return priority[items[i].Kind] < priority[items[j].Kind]
		}
		if items[i].RoomName != items[j].RoomName {
			return items[i].RoomName < items[j].RoomName
		}
		return items[i].TimeRange < items[j].TimeRange
	})
	for _, it := range items {
		label := clockFromMinutes(it._sortFrom)
		if len(cal.Agenda) == 0 || cal.Agenda[len(cal.Agenda)-1].TimeLabel != label {
			cal.Agenda = append(cal.Agenda, agendaGroup{TimeLabel: label})
		}
		g := &cal.Agenda[len(cal.Agenda)-1]
		g.Items = append(g.Items, it)
	}
	cal.HasAgenda = len(cal.Agenda) > 0

	nowLocal := now.In(wib)
	nowMin := minutesFrom(base, now)
	if local.Format("2006-01-02") == nowLocal.Format("2006-01-02") && nowMin >= open && nowMin <= shut {
		cal.ShowNow = true
		cal.NowTopPx = (nowMin - open) * calendarPxPerMinute
		cal.NowLabel = nowLocal.Format("15:04")
		cal.NowStyle = template.CSS(fmt.Sprintf("top:%dpx", cal.NowTopPx))
	}
	return cal
}

var hariIndonesia = [...]string{"Minggu", "Senin", "Selasa", "Rabu", "Kamis", "Jumat", "Sabtu"}
var bulanIndonesia = [...]string{"Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}

// tanggalWIB formats a date the way the console speaks: Indonesian weekday and
// month names, e.g. "Minggu, 20 Desember 2026".
func tanggalWIB(t time.Time) string {
	local := t.In(wib)
	return fmt.Sprintf("%s, %d %s %d", hariIndonesia[int(local.Weekday())], local.Day(), bulanIndonesia[int(local.Month())-1], local.Year())
}

// buildHealthGroups turns flat room sync rows into calendar groups in the same
// lane order as the calendar. Both /bookings and /settings render from it.
func buildHealthGroups(resources []booking.Resource, rows []calendarRow) []calendarHealthGroup {
	if len(resources) == 0 {
		if len(rows) == 0 {
			return nil
		}
	}
	byID := make(map[string]calendarRow, len(rows))
	for _, row := range rows {
		byID[row.Resource] = row
	}
	var out []calendarHealthGroup
	groupIdx := map[string]int{}
	for _, res := range sortedCalendarRooms(resources) {
		group := resourceRoomGroup(res)
		gi, ok := groupIdx[group.Key]
		if !ok {
			gi = len(out)
			groupIdx[group.Key] = gi
			out = append(out, calendarHealthGroup{Key: group.Key, Label: group.Label, Account: group.Account})
		}
		row, ok := byID[res.ID]
		if !ok {
			row = calendarRow{Resource: res.ID, Name: res.Name, Calendar: res.GoogleCalendarID}
		}
		if row.Name == "" {
			row.Name = res.Name
		}
		row.GoogleAccount = res.GoogleAccount
		if meta, known := knownCalendarRooms[res.ID]; known {
			row.Code, row.Tone = meta.code, meta.tone
		} else {
			row.Code, row.Tone = roomShortCode(res.Name, res.ID), 0
		}
		if out[gi].Account == "" {
			if acct := groupAccountAddress(res); acct != "" {
				out[gi].Account = acct
			}
		}
		if out[gi].Calendar == "" && row.Calendar != "" {
			out[gi].Calendar = row.Calendar
		}
		out[gi].Rooms = append(out[gi].Rooms, row)
	}
	for i := range out {
		g := &out[i]
		var anyErr, anyMissing, anyStale, allSynced bool
		allSynced = len(g.Rooms) > 0
		for _, row := range g.Rooms {
			if row.Error != "" && !anyErr {
				anyErr = true
				g.Error = row.Error
			}
			if row.Calendar == "" {
				anyMissing = true
			}
			if row.Stale {
				anyStale = true
			}
			if row.Synced == "" {
				allSynced = false
			} else if row.Synced > g.Synced {
				g.Synced = row.Synced
			}
		}
		switch {
		case anyErr:
			g.State, g.StateLabel = "danger", "gagal"
		case anyMissing:
			g.State, g.StateLabel = "off", "belum terhubung"
		case anyStale:
			g.State, g.StateLabel = "warn", "tertunda"
		case allSynced:
			g.State, g.StateLabel = "on", "terhubung"
			g.Healthy = true
		default:
			g.State, g.StateLabel = "warn", "menunggu"
		}
	}
	return out
}

func summarizeCalendarHealth(groups []calendarHealthGroup) (string, bool) {
	if len(groups) == 0 {
		return "", false
	}
	connected, issues, rooms := 0, 0, 0
	for _, g := range groups {
		rooms += len(g.Rooms)
		if g.Healthy {
			connected++
		} else {
			issues++
		}
	}
	if issues == 0 {
		return fmt.Sprintf("%d/%d kalender Google terhubung · %d ruang", connected, len(groups), rooms), false
	}
	return fmt.Sprintf("%d/%d kalender Google terhubung · %d ruang · %d perlu diperiksa", connected, len(groups), rooms, issues), true
}
