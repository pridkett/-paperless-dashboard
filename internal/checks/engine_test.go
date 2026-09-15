package checks

import (
	"testing"
	"time"

	"github.com/pridkett/paperless-dashboard/internal/config"
	"github.com/pridkett/paperless-dashboard/internal/paperless"
)

var now = time.Date(2026, time.July, 7, 12, 0, 0, 0, time.Local)

func TestBuildPeriodsMonthly(t *testing.T) {
	ck := config.Check{Frequency: "monthly", Lookback: 12}
	periods := buildPeriods(ck, now, time.Time{})

	if len(periods) != 12 {
		t.Fatalf("got %d periods, want 12", len(periods))
	}
	if periods[0].Label != "Aug 2025" {
		t.Errorf("first period = %q, want Aug 2025", periods[0].Label)
	}
	if periods[11].Label != "Jul 2026" {
		t.Errorf("last period = %q, want Jul 2026", periods[11].Label)
	}
	if !periods[11].End.Equal(time.Date(2026, time.August, 1, 0, 0, 0, 0, time.Local)) {
		t.Errorf("last period end = %v, want Aug 1 2026", periods[11].End)
	}
}

func TestBuildPeriodsQuarterly(t *testing.T) {
	ck := config.Check{Frequency: "quarterly", Lookback: 4}
	periods := buildPeriods(ck, now, time.Time{})

	want := []string{"Q4 2025", "Q1 2026", "Q2 2026", "Q3 2026"}
	for i, w := range want {
		if periods[i].Label != w {
			t.Errorf("period %d = %q, want %q", i, periods[i].Label, w)
		}
	}
}

func TestClassify(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 3}
	periods := buildPeriods(ck, now, time.Time{}) // May, Jun, Jul 2026

	docs := []paperless.Document{
		{Created: "2026-05-14"}, // May present
		// June missing, July (current) empty
	}
	e.classify(ck, periods, docs, now)

	if periods[0].Status != StatusOK {
		t.Errorf("May = %s, want ok", periods[0].Status)
	}
	if periods[1].Status != StatusMissing {
		t.Errorf("Jun = %s, want missing", periods[1].Status)
	}
	// July 7 with default 31-day grace: current month still pending.
	if periods[2].Status != StatusPending {
		t.Errorf("Jul = %s, want pending", periods[2].Status)
	}
}

func TestClassifyGraceExpired(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 2, GraceDays: 5}
	periods := buildPeriods(ck, now, time.Time{}) // Jun, Jul 2026
	e.classify(ck, periods, nil, now)

	// July 7 is past a 5-day grace window: current month is missing.
	if periods[1].Status != StatusMissing {
		t.Errorf("Jul = %s, want missing", periods[1].Status)
	}
}

func TestClassifyYearlyExpectedMonth(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "yearly", Lookback: 2, ExpectedMonth: 7}
	periods := buildPeriods(ck, now, time.Time{}) // 2025, 2026
	e.classify(ck, periods, nil, now)

	if periods[0].Status != StatusMissing {
		t.Errorf("2025 = %s, want missing", periods[0].Status)
	}
	// Expected in July; it's only July 7, so 2026 is still pending.
	if periods[1].Status != StatusPending {
		t.Errorf("2026 = %s, want pending", periods[1].Status)
	}

	// After August 1 the expected month has passed: missing.
	later := time.Date(2026, time.August, 2, 0, 0, 0, 0, time.Local)
	periods = buildPeriods(ck, later, time.Time{})
	e.classify(ck, periods, nil, later)
	if periods[1].Status != StatusMissing {
		t.Errorf("2026 after due date = %s, want missing", periods[1].Status)
	}
}

func TestFirstOfMonthUTCStaysInItsMonth(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 3}
	periods := buildPeriods(ck, now, time.Time{}) // May, Jun, Jul 2026

	// A statement dated June 1 that Paperless serializes as UTC midnight.
	// In any timezone west of UTC this instant is still May 31 locally,
	// but it must be bucketed by its calendar date: June.
	docs := []paperless.Document{
		{ID: 7, Title: "Freedom Mortgage Jun 2026", Created: "2026-06-01T00:00:00Z"},
	}
	e.classify(ck, periods, docs, now)

	if periods[0].Status != StatusMissing {
		t.Errorf("May = %s, want missing (doc belongs to June)", periods[0].Status)
	}
	if periods[1].Status != StatusOK || periods[1].DocID != 7 {
		t.Errorf("Jun = %s (doc %d), want ok with doc 7", periods[1].Status, periods[1].DocID)
	}
}

func TestCreatedDateFieldPreferred(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 2}
	periods := buildPeriods(ck, now, time.Time{}) // Jun, Jul 2026

	// created_date (the date shown in the Paperless UI) wins over the
	// created instant when both are present.
	docs := []paperless.Document{
		{ID: 8, Created: "2026-05-31T22:00:00Z", CreatedDate: "2026-06-01"},
	}
	e.classify(ck, periods, docs, now)

	if periods[0].Status != StatusOK {
		t.Errorf("Jun = %s, want ok via created_date", periods[0].Status)
	}
}

func TestPeriodLinksToNewestDocument(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 2}
	periods := buildPeriods(ck, now, time.Time{}) // Jun, Jul 2026

	docs := []paperless.Document{
		{ID: 1, Title: "early", Created: "2026-06-02"},
		{ID: 2, Title: "late", Created: "2026-06-20"},
	}
	e.classify(ck, periods, docs, now)

	if periods[0].DocID != 2 || periods[0].Doc != "late" {
		t.Errorf("Jun links to doc %d (%q), want the newest (2, late)", periods[0].DocID, periods[0].Doc)
	}
	if periods[0].Count != 2 {
		t.Errorf("Jun count = %d, want 2", periods[0].Count)
	}
	if periods[1].DocID != 0 {
		t.Errorf("empty Jul has DocID %d, want 0", periods[1].DocID)
	}
}

func TestRFC3339CreatedDates(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "monthly", Lookback: 2}
	periods := buildPeriods(ck, now, time.Time{})

	docs := []paperless.Document{{Created: "2026-06-15T10:30:00-04:00"}}
	e.classify(ck, periods, docs, now)
	if periods[0].Status != StatusOK {
		t.Errorf("Jun with RFC3339 date = %s, want ok", periods[0].Status)
	}
}

func TestBuildPeriodsWeekly(t *testing.T) {
	ck := config.Check{Frequency: "weekly", Lookback: 4}
	periods := buildPeriods(ck, now, time.Time{}) // now is Tue Jul 7 2026

	want := []string{"Jun 15", "Jun 22", "Jun 29", "Jul 6"}
	for i, w := range want {
		if periods[i].Label != w {
			t.Errorf("period %d = %q, want %q", i, periods[i].Label, w)
		}
	}
	if periods[3].Start.Weekday() != time.Monday {
		t.Errorf("weeks start on %s, want Monday", periods[3].Start.Weekday())
	}
	if !periods[3].End.Equal(time.Date(2026, time.July, 13, 0, 0, 0, 0, time.Local)) {
		t.Errorf("last week ends %v, want Jul 13", periods[3].End)
	}
}

func TestBuildPeriodsWeeklySundayStart(t *testing.T) {
	ck := config.Check{Frequency: "weekly", Lookback: 2, WeekStart: "Sunday"}
	periods := buildPeriods(ck, now, time.Time{})

	if periods[1].Label != "Jul 5" {
		t.Errorf("current week = %q, want Jul 5 (Sunday start)", periods[1].Label)
	}
}

func TestBuildPeriodsBiweeklyAnchored(t *testing.T) {
	// Jun 8 2026 is a Monday; the cycle is Jun 8, Jun 22, Jul 6, ...
	ck := config.Check{Frequency: "biweekly", Lookback: 3, AnchorDate: "2026-06-08"}
	anchor, ok := ck.Anchor()
	if !ok {
		t.Fatal("anchor did not parse")
	}
	periods := buildPeriods(ck, now, anchor)

	want := []string{"Jun 8–21", "Jun 22–Jul 5", "Jul 6–19"}
	for i, w := range want {
		if periods[i].Label != w {
			t.Errorf("period %d = %q, want %q", i, periods[i].Label, w)
		}
	}
	// The off-cycle alignment would have put the current period at Jun 29.
	if !periods[2].Start.Equal(time.Date(2026, time.July, 6, 0, 0, 0, 0, time.Local)) {
		t.Errorf("current period starts %v, want Jul 6", periods[2].Start)
	}
}

func TestBiweeklyAnchorMidPeriodDate(t *testing.T) {
	// An anchor need not be the first day of a period: any date within an
	// on-cycle period picks the same alignment.
	ck := config.Check{Frequency: "biweekly", Lookback: 2, AnchorDate: "2026-06-11"}
	anchor, _ := ck.Anchor()
	periods := buildPeriods(ck, now, anchor)

	if !periods[1].Start.Equal(time.Date(2026, time.July, 6, 0, 0, 0, 0, time.Local)) {
		t.Errorf("current period starts %v, want Jul 6", periods[1].Start)
	}
}

func TestDeriveAnchorFromDocuments(t *testing.T) {
	// Statements land in the weeks of Jun 8 and Jun 22 — the Jul 6 cycle.
	docs := []paperless.Document{
		{Created: "2026-06-10"},
		{Created: "2026-06-24"},
	}
	anchor, ok := deriveAnchor(docs, time.Monday)
	if !ok {
		t.Fatal("deriveAnchor found nothing")
	}
	if !anchor.Equal(time.Date(2026, time.June, 8, 0, 0, 0, 0, time.Local)) {
		t.Fatalf("anchor = %v, want Jun 8 2026", anchor)
	}

	ck := config.Check{Frequency: "biweekly", Lookback: 3}
	periods := buildPeriods(ck, now, anchor)
	if periods[0].Label != "Jun 8–21" {
		t.Errorf("first period = %q, want Jun 8–21", periods[0].Label)
	}
}

func TestDeriveAnchorIgnoresOneStrayDocument(t *testing.T) {
	// Three on-cycle statements outvote one filed a week late, so the grid
	// does not shift.
	docs := []paperless.Document{
		{Created: "2026-05-11"},
		{Created: "2026-05-25"},
		{Created: "2026-06-08"},
		{Created: "2026-06-17"}, // stray, off-cycle week
	}
	anchor, ok := deriveAnchor(docs, time.Monday)
	if !ok {
		t.Fatal("deriveAnchor found nothing")
	}
	if !anchor.Equal(time.Date(2026, time.May, 11, 0, 0, 0, 0, time.Local)) {
		t.Errorf("anchor = %v, want May 11 2026", anchor)
	}
}

func TestDeriveAnchorTieGoesToNewest(t *testing.T) {
	// One week on each alignment: the more recent one wins, because a
	// changed schedule should take effect rather than be averaged away.
	docs := []paperless.Document{
		{Created: "2026-06-08"},
		{Created: "2026-06-15"},
	}
	anchor, ok := deriveAnchor(docs, time.Monday)
	if !ok {
		t.Fatal("deriveAnchor found nothing")
	}
	if !anchor.Equal(time.Date(2026, time.June, 15, 0, 0, 0, 0, time.Local)) {
		t.Errorf("anchor = %v, want Jun 15 2026", anchor)
	}
}

func TestDeriveAnchorNoDocuments(t *testing.T) {
	if _, ok := deriveAnchor(nil, time.Monday); ok {
		t.Error("deriveAnchor should report nothing for an empty document set")
	}
}

func TestClassifyBiweekly(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "biweekly", Lookback: 3, AnchorDate: "2026-06-08"}
	anchor, _ := ck.Anchor()
	periods := buildPeriods(ck, now, anchor) // Jun 8, Jun 22, Jul 6

	docs := []paperless.Document{{ID: 3, Created: "2026-06-09"}}
	e.classify(ck, periods, docs, now)

	if periods[0].Status != StatusOK {
		t.Errorf("Jun 8 = %s, want ok", periods[0].Status)
	}
	if periods[1].Status != StatusMissing {
		t.Errorf("Jun 22 = %s, want missing", periods[1].Status)
	}
	// Jul 6 started yesterday; the default 14-day grace keeps it pending.
	if periods[2].Status != StatusPending {
		t.Errorf("Jul 6 = %s, want pending", periods[2].Status)
	}
}

func TestClassifyWeeklyGrace(t *testing.T) {
	e := &Engine{}
	ck := config.Check{Frequency: "weekly", Lookback: 3}
	periods := buildPeriods(ck, now, time.Time{}) // Jun 22, Jun 29, Jul 6
	e.classify(ck, periods, nil, now)

	if periods[1].Status != StatusMissing {
		t.Errorf("Jun 29 = %s, want missing", periods[1].Status)
	}
	if periods[2].Status != StatusPending {
		t.Errorf("Jul 6 = %s, want pending", periods[2].Status)
	}
}

func TestWeekLabelShowsYearOutsideCurrent(t *testing.T) {
	ck := config.Check{Frequency: "weekly", Lookback: 30}
	periods := buildPeriods(ck, now, time.Time{})

	if got := periods[0].Label; got != "Dec 15 2025" {
		t.Errorf("first period = %q, want Dec 15 2025", got)
	}
}

// TestBiweeklyAcrossDST pins down why weeksBetween rounds: in a zone that
// observes daylight saving, the week containing the transition is 167 or 169
// hours long, and a truncating day count would put the cycle a week off.
func TestBiweeklyAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata available")
	}
	defer func(orig *time.Location) { time.Local = orig }(time.Local)
	time.Local = ny

	// US clocks spring forward on Mar 8 2026. Anchor a cycle before it and
	// check the grid still lands on the right Mondays afterwards.
	ck := config.Check{Frequency: "biweekly", Lookback: 4, AnchorDate: "2026-02-09"}
	anchor, ok := ck.Anchor()
	if !ok {
		t.Fatal("anchor did not parse")
	}
	april := time.Date(2026, time.April, 8, 12, 0, 0, 0, time.Local)
	periods := buildPeriods(ck, april, anchor)

	want := []time.Time{
		time.Date(2026, time.February, 23, 0, 0, 0, 0, time.Local),
		time.Date(2026, time.March, 9, 0, 0, 0, 0, time.Local),
		time.Date(2026, time.March, 23, 0, 0, 0, 0, time.Local),
		time.Date(2026, time.April, 6, 0, 0, 0, 0, time.Local),
	}
	for i, w := range want {
		if !periods[i].Start.Equal(w) {
			t.Errorf("period %d starts %v, want %v", i, periods[i].Start, w)
		}
		if h := periods[i].Start.Hour(); h != 0 {
			t.Errorf("period %d starts at %02d:00, want local midnight", i, h)
		}
	}
}
