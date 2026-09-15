// Package checks evaluates document-freshness rules against a Paperless-NGX
// instance. Each check divides its lookback window into periods (weeks,
// fortnights, months, quarters, or years) and classifies every period as OK,
// missing, or pending (the current period, still within its grace window).
//
// Every frequency but biweekly has period boundaries the calendar alone
// determines. A 14-day cycle does not: it has two possible alignments, and
// picking one requires an anchor — either configured, or inferred from the
// documents already filed.
package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/pridkett/paperless-dashboard/internal/config"
	"github.com/pridkett/paperless-dashboard/internal/currency"
	"github.com/pridkett/paperless-dashboard/internal/paperless"
)

// PeriodStatus classifies one period of one check.
type PeriodStatus string

const (
	StatusOK      PeriodStatus = "ok"
	StatusMissing PeriodStatus = "missing"
	StatusPending PeriodStatus = "pending" // current period, grace window still open
)

// Period is one time bucket within a check's lookback window, oldest first.
type Period struct {
	Label  string // e.g. "Jan 2026", "Q3 2025", "2024"
	Start  time.Time
	End    time.Time // exclusive
	Status PeriodStatus
	Count  int    // documents found in this period
	DocID  int    // newest document in this period (0 if none)
	Doc    string // title of that document

	newestCreated string // raw created stamp of DocID, for newest-wins comparison
}

// AnchorSource says how a biweekly check's cycle alignment was decided.
type AnchorSource string

const (
	AnchorNone       AnchorSource = ""
	AnchorConfigured AnchorSource = "configured" // anchor_date in the config file
	AnchorDerived    AnchorSource = "derived"    // inferred from the documents
	AnchorFallback   AnchorSource = "fallback"   // nothing to go on yet
)

// FieldValue is the most recent value seen for a tracked custom field.
type FieldValue struct {
	Name  string
	Value string
}

// Result is the evaluation of one check.
type Result struct {
	Check        config.Check
	Periods      []Period
	Missing      int // periods with StatusMissing
	Total        int
	LatestDoc    string // title of newest matching document
	LatestID     int    // its Paperless document ID (0 if none)
	LatestDate   time.Time
	CustomValues []FieldValue
	Anchor       time.Time    // biweekly only: first day of an on-cycle period
	AnchorFrom   AnchorSource // how that anchor was decided
	Err          string       // non-empty if the check could not be evaluated
}

// AnchorNote explains a biweekly check's cycle alignment, so a surprising
// grid is explainable rather than mysterious. It is empty for every other
// frequency, whose periods follow the calendar.
func (r Result) AnchorNote() string {
	switch r.AnchorFrom {
	case AnchorConfigured:
		return "Cycle anchored to " + r.Anchor.Format("Jan 2, 2006")
	case AnchorDerived:
		return "Cycle inferred from your documents, starting " + r.Anchor.Format("Jan 2, 2006")
	case AnchorFallback:
		return "Cycle will align to your documents once one arrives"
	}
	return ""
}

// Healthy reports whether the check has no missing periods and no error.
func (r Result) Healthy() bool { return r.Err == "" && r.Missing == 0 }

// Engine evaluates checks against one Paperless client.
type Engine struct {
	Client *paperless.Client
}

// Evaluate runs every check. Individual check failures (e.g. a misspelled
// correspondent) are reported in the Result rather than aborting the run.
func (e *Engine) Evaluate(ctx context.Context, cks []config.Check, now time.Time) []Result {
	results := make([]Result, len(cks))
	for i, ck := range cks {
		results[i] = e.evaluate(ctx, ck, now)
	}
	return results
}

func (e *Engine) evaluate(ctx context.Context, ck config.Check, now time.Time) Result {
	res := Result{Check: ck}

	filter, err := e.buildFilter(ctx, ck)
	if err != nil {
		res.Err = err.Error()
		return res
	}

	anchor, configured := ck.Anchor()
	res.AnchorFrom = anchorSource(ck, configured)

	periods := buildPeriods(ck, now, anchor)
	if len(periods) == 0 {
		res.Err = "no periods to evaluate"
		return res
	}
	filter.CreatedFrom = periods[0].Start
	filter.CreatedTo = periods[len(periods)-1].End.AddDate(0, 0, -1)
	if res.AnchorFrom == AnchorFallback {
		// The grid is about to be rebuilt around whatever the documents say,
		// which can shift it a week either way: fetch a little wider so no
		// document near the edges falls outside the query.
		filter.CreatedFrom = filter.CreatedFrom.AddDate(0, 0, -7)
		filter.CreatedTo = filter.CreatedTo.AddDate(0, 0, 7)
	}

	docs, err := e.Client.Documents(ctx, filter)
	if err != nil {
		res.Err = err.Error()
		return res
	}

	if res.AnchorFrom == AnchorFallback {
		if derived, ok := deriveAnchor(docs, ck.WeekStartDay()); ok {
			anchor, res.AnchorFrom = derived, AnchorDerived
			periods = buildPeriods(ck, now, anchor)
		}
	}
	res.Anchor = anchor

	e.classify(ck, periods, docs, now)
	res.Periods = periods
	res.Total = len(periods)
	for _, p := range periods {
		if p.Status == StatusMissing {
			res.Missing++
		}
	}

	e.latestInfo(ctx, &res, docs)
	return res
}

func (e *Engine) buildFilter(ctx context.Context, ck config.Check) (paperless.Filter, error) {
	var f paperless.Filter
	var err error
	if ck.Correspondent != "" {
		if f.CorrespondentID, err = e.Client.CorrespondentID(ctx, ck.Correspondent); err != nil {
			return f, err
		}
	}
	if ck.DocumentType != "" {
		if f.DocumentTypeID, err = e.Client.DocumentTypeID(ctx, ck.DocumentType); err != nil {
			return f, err
		}
	}
	for _, tag := range ck.Tags {
		id, err := e.Client.TagID(ctx, tag)
		if err != nil {
			return f, err
		}
		f.TagIDs = append(f.TagIDs, id)
	}
	return f, nil
}

// anchorSource reports how a check's cycle alignment is decided before any
// documents have been fetched. Only biweekly checks need one.
func anchorSource(ck config.Check, configured bool) AnchorSource {
	switch {
	case ck.Frequency != "biweekly":
		return AnchorNone
	case configured:
		return AnchorConfigured
	default:
		return AnchorFallback
	}
}

// buildPeriods returns the check's time buckets, oldest first, ending with
// the period containing now. anchor aligns the biweekly cycle and is ignored
// by every other frequency; a zero anchor falls back to a fixed epoch.
func buildPeriods(ck config.Check, now time.Time, anchor time.Time) []Period {
	var periods []Period
	switch ck.Frequency {
	case "weekly":
		cur := startOfWeek(now, ck.WeekStartDay())
		for i := ck.Lookback - 1; i >= 0; i-- {
			start := cur.AddDate(0, 0, -7*i)
			periods = append(periods, Period{
				Label: weekLabel(start, now),
				Start: start,
				End:   start.AddDate(0, 0, 7),
			})
		}
	case "biweekly":
		cur := alignBiweekly(startOfWeek(now, ck.WeekStartDay()), anchor, ck.WeekStartDay())
		for i := ck.Lookback - 1; i >= 0; i-- {
			start := cur.AddDate(0, 0, -14*i)
			periods = append(periods, Period{
				Label: spanLabel(start, start.AddDate(0, 0, 13), now),
				Start: start,
				End:   start.AddDate(0, 0, 14),
			})
		}
	case "quarterly":
		q := (int(now.Month()) - 1) / 3
		cur := time.Date(now.Year(), time.Month(q*3+1), 1, 0, 0, 0, 0, time.Local)
		for i := ck.Lookback - 1; i >= 0; i-- {
			start := cur.AddDate(0, -3*i, 0)
			periods = append(periods, Period{
				Label: fmt.Sprintf("Q%d %d", (int(start.Month())-1)/3+1, start.Year()),
				Start: start,
				End:   start.AddDate(0, 3, 0),
			})
		}
	case "yearly":
		for i := ck.Lookback - 1; i >= 0; i-- {
			start := time.Date(now.Year()-i, time.January, 1, 0, 0, 0, 0, time.Local)
			periods = append(periods, Period{
				Label: fmt.Sprintf("%d", start.Year()),
				Start: start,
				End:   start.AddDate(1, 0, 0),
			})
		}
	default: // monthly
		cur := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
		for i := ck.Lookback - 1; i >= 0; i-- {
			start := cur.AddDate(0, -i, 0)
			periods = append(periods, Period{
				Label: start.Format("Jan 2006"),
				Start: start,
				End:   start.AddDate(0, 1, 0),
			})
		}
	}
	return periods
}

// classify marks each period OK, missing, or pending based on the documents
// found and, for the current period, the check's grace rules.
func (e *Engine) classify(ck config.Check, periods []Period, docs []paperless.Document, now time.Time) {
	for _, doc := range docs {
		created, err := doc.CreatedTime()
		if err != nil {
			continue
		}
		for i := range periods {
			if !created.Before(periods[i].Start) && created.Before(periods[i].End) {
				periods[i].Count++
				// Remember the newest document so the dashboard can link to it.
				if periods[i].DocID == 0 || doc.Created > periods[i].newestCreated {
					periods[i].DocID = doc.ID
					periods[i].Doc = doc.Title
					periods[i].newestCreated = doc.Created
				}
				break
			}
		}
	}

	for i := range periods {
		p := &periods[i]
		if p.Count > 0 {
			p.Status = StatusOK
			continue
		}
		p.Status = StatusMissing
		if !p.End.After(now) {
			continue // fully in the past: definitively missing
		}
		// Current period: apply grace rules before declaring it missing.
		if ck.Frequency == "yearly" && ck.ExpectedMonth > 0 {
			// Not yet due until the expected filing month (plus grace) passes.
			due := time.Date(p.Start.Year(), time.Month(ck.ExpectedMonth), 1, 0, 0, 0, 0, time.Local).
				AddDate(0, 1, ck.GraceDays)
			if now.Before(due) {
				p.Status = StatusPending
			}
			continue
		}
		grace := ck.GraceDays
		if grace <= 0 {
			grace = defaultGraceDays(ck.Frequency)
		}
		if now.Before(p.Start.AddDate(0, 0, grace)) {
			p.Status = StatusPending
		}
	}
}

// defaultGraceDays is how far into a new period we wait before flagging it:
// most bills arrive within the period itself, so the whole period is grace.
func defaultGraceDays(freq string) int {
	switch freq {
	case "weekly":
		return 7
	case "biweekly":
		return 14
	case "quarterly":
		return 92
	case "yearly":
		return 366
	default:
		return 31
	}
}

// biweeklyEpoch is the cycle alignment used when a check has neither a
// configured anchor nor any documents to infer one from: arbitrary, but fixed,
// so the grid at least stays put between runs.
var biweeklyEpoch = time.Date(1970, time.January, 5, 0, 0, 0, 0, time.Local)

// startOfWeek returns local midnight on the first day of the week containing
// t, where first is the weekday a week begins on.
func startOfWeek(t time.Time, first time.Weekday) time.Time {
	back := (int(t.Weekday()) - int(first) + 7) % 7
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -back)
}

// alignBiweekly nudges week back by one week when needed so that it sits on
// the same 14-day cadence as the anchor.
func alignBiweekly(week, anchor time.Time, first time.Weekday) time.Time {
	if anchor.IsZero() {
		anchor = biweeklyEpoch
	}
	if weeksBetween(startOfWeek(anchor, first), week)%2 != 0 {
		return week.AddDate(0, 0, -7)
	}
	return week
}

// weeksBetween counts whole weeks between two week starts, as a non-negative
// number. Rounding the day count keeps a daylight-saving transition in the
// middle from throwing the parity off by a week.
func weeksBetween(a, b time.Time) int {
	weeks := int(math.Round(b.Sub(a).Hours()/24)) / 7
	if weeks < 0 {
		weeks = -weeks
	}
	return weeks
}

// deriveAnchor infers a biweekly cycle from the documents themselves. Each
// document's week sits on one of the two possible alignments; whichever holds
// more distinct document weeks is taken as the real cycle, with the newest
// document breaking a tie. Voting this way means one skipped statement cannot
// shift the whole grid. The returned anchor is the oldest on-cycle week seen.
func deriveAnchor(docs []paperless.Document, first time.Weekday) (time.Time, bool) {
	weeks := make(map[time.Time]bool)
	for _, doc := range docs {
		created, err := doc.CreatedTime()
		if err != nil {
			continue
		}
		weeks[startOfWeek(created, first)] = true
	}
	if len(weeks) == 0 {
		return time.Time{}, false
	}

	ref := startOfWeek(biweeklyEpoch, first)
	var counts [2]int
	var newest time.Time
	oldest := map[int]time.Time{}
	for week := range weeks {
		side := weeksBetween(ref, week) % 2
		counts[side]++
		if week.After(newest) {
			newest = week
		}
		if cur, ok := oldest[side]; !ok || week.Before(cur) {
			oldest[side] = week
		}
	}

	winner := 0
	switch {
	case counts[1] > counts[0]:
		winner = 1
	case counts[0] == counts[1]:
		winner = weeksBetween(ref, newest) % 2
	}
	return oldest[winner], true
}

// weekLabel names a weekly period by its first day, adding the year only when
// it is not the current one so the common case stays compact.
func weekLabel(start, now time.Time) string {
	if start.Year() == now.Year() {
		return start.Format("Jan 2")
	}
	return start.Format("Jan 2 2006")
}

// spanLabel names a multi-week period by its first and last day, e.g.
// "Jun 1–14" within a month or "Jun 29–Jul 12" across one.
func spanLabel(start, last, now time.Time) string {
	label := fmt.Sprintf("%s\u2013%s", start.Format("Jan 2"), last.Format("Jan 2"))
	if start.Month() == last.Month() {
		label = fmt.Sprintf("%s\u2013%d", start.Format("Jan 2"), last.Day())
	}
	if start.Year() != now.Year() {
		label += " " + start.Format("2006")
	}
	return label
}

// latestInfo records the newest document's title/date and its tracked custom
// field values on the result.
func (e *Engine) latestInfo(ctx context.Context, res *Result, docs []paperless.Document) {
	if len(docs) == 0 {
		return
	}
	sorted := make([]paperless.Document, len(docs))
	copy(sorted, docs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Created > sorted[j].Created })
	newest := sorted[0]

	res.LatestDoc = newest.Title
	res.LatestID = newest.ID
	if t, err := newest.CreatedTime(); err == nil {
		res.LatestDate = t
	}

	for _, name := range res.Check.CustomFields {
		field, err := e.Client.CustomField(ctx, name)
		if err != nil {
			res.CustomValues = append(res.CustomValues, FieldValue{Name: name, Value: "unknown field"})
			continue
		}
		for _, cf := range newest.CustomFields {
			if cf.Field == field.ID {
				res.CustomValues = append(res.CustomValues, FieldValue{
					Name:  name,
					Value: formatFieldValue(field, rawToString(cf.Value)),
				})
				break
			}
		}
	}
}

// formatFieldValue renders one custom field value for display. Monetary
// fields get a currency symbol and grouped digits; a value that already
// names its currency keeps that one, and a bare value inherits the currency
// the field itself defaults to, which is what the Paperless UI shows.
func formatFieldValue(f paperless.CustomField, raw string) string {
	if !f.Monetary() {
		return raw
	}
	code, amount := currency.Split(raw)
	if code == "" {
		code = f.ExtraData.DefaultCurrency
	}
	return currency.Format(code, amount)
}

func rawToString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}
