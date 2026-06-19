package database

import (
	"strings"
	"testing"
	"time"
)

func TestQueryRecorderKeepsSlowDatabaseReadDetails(t *testing.T) {
	rec := newQueryRecorder(10*time.Millisecond, 4)
	started := time.Now().Add(-25 * time.Millisecond)

	rec.Record(started, QueryObservation{
		Operation:       "GetMessages",
		Source:          "http.handleDashboardOverview",
		Query:           "SELECT  *\nFROM MSG WHERE talker = ?",
		Rows:            3,
		ScannedMessages: 42,
	}, nil)

	snap := rec.Snapshot()
	if snap.TotalCount != 1 {
		t.Fatalf("TotalCount = %d, want 1", snap.TotalCount)
	}
	if snap.SlowCount != 1 {
		t.Fatalf("SlowCount = %d, want 1", snap.SlowCount)
	}
	if len(snap.Recent) != 1 || len(snap.Slow) != 1 {
		t.Fatalf("recent/slow lengths = %d/%d, want 1/1", len(snap.Recent), len(snap.Slow))
	}
	got := snap.Slow[0]
	if !got.Slow {
		t.Fatal("slow observation Slow = false, want true")
	}
	if got.Operation != "GetMessages" || got.Source != "http.handleDashboardOverview" {
		t.Fatalf("operation/source = %q/%q, want GetMessages/http.handleDashboardOverview", got.Operation, got.Source)
	}
	if !strings.Contains(got.Query, "SELECT * FROM MSG") {
		t.Fatalf("Query = %q, want compact SQL text", got.Query)
	}
	if got.Rows != 3 || got.ScannedMessages != 42 {
		t.Fatalf("rows/scanned = %d/%d, want 3/42", got.Rows, got.ScannedMessages)
	}
	if got.DurationMS < 10 {
		t.Fatalf("DurationMS = %d, want >= 10", got.DurationMS)
	}
}

func TestServiceClearQueryObservabilityResetsRecorder(t *testing.T) {
	rec := newQueryRecorder(10*time.Millisecond, 4)
	rec.Record(time.Now().Add(-25*time.Millisecond), QueryObservation{Operation: "GetMessages", Rows: 2}, nil)
	rec.Record(time.Now(), QueryObservation{Operation: "GetMessages", Rows: 0}, assertErrorString("read failed"))
	s := &Service{queryRecorder: rec}

	deleted := s.ClearQueryObservability()

	if deleted != 2 {
		t.Fatalf("ClearQueryObservability deleted = %d, want 2", deleted)
	}
	snap := s.QueryObservability()
	if snap.TotalCount != 0 || snap.SlowCount != 0 || snap.ErrorCount != 0 || len(snap.Recent) != 0 || len(snap.Slow) != 0 {
		t.Fatalf("snapshot after clear = %#v, want empty counters and lists", snap)
	}
}

type assertErrorString string

func (e assertErrorString) Error() string { return string(e) }
