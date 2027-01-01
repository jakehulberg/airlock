package operations

import (
	"testing"
	"time"
)

func TestTransitions(t *testing.T) {
	for _, tc := range []struct{ from, action, want string }{{"draft", "queue", "queued"}, {"failed", "retry", "queued"}, {"awaiting_approval", "approve", "queued"}, {"awaiting_approval", "reject", "cancelled"}, {"queued", "cancel", "cancelled"}} {
		got, err := Transition(tc.from, tc.action)
		if err != nil || got != tc.want {
			t.Fatalf("%+v: %s %v", tc, got, err)
		}
	}
	for _, state := range []string{"completed", "running", "uncertain", "cancelled"} {
		if _, err := Transition(state, "retry"); err == nil {
			t.Fatalf("retry accepted from %s", state)
		}
	}
}
func TestWorkflowValidation(t *testing.T) {
	w := Workflow{Name: "test", Steps: []Step{{Key: "a", AgentID: "x", Prompt: "a"}, {Key: "b", AgentID: "x", Prompt: "b", Needs: []string{"a"}}}}
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
	w.Steps[0].Needs = []string{"b"}
	if w.Validate() == nil {
		t.Fatal("cycle accepted")
	}
	w.Steps[0].Needs = []string{"missing"}
	if w.Validate() == nil {
		t.Fatal("missing dependency accepted")
	}
}
func TestScheduleTimezone(t *testing.T) {
	s := Schedule{Cron: "0 8 * * *", Timezone: "America/Chicago"}
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	next, err := s.NextAfter(at)
	if err != nil || next.Hour() != 8 || next.UTC().Hour() != 14 {
		t.Fatalf("%v %v", next, err)
	}
	s.Timezone = "invalid"
	if _, err = s.NextAfter(at); err == nil {
		t.Fatal("invalid timezone accepted")
	}
	s.Timezone = "UTC"
	s.Cron = "CRON_TZ=UTC 0 8 * * *"
	if _, err = s.NextAfter(at); err == nil {
		t.Fatal("timezone override accepted")
	}
}

func TestTwiceDaily(t *testing.T) {
	s := Schedule{DailyTimes: []string{"18:45", "08:15"}, Timezone: "America/Chicago"}
	at := time.Date(2027, 3, 13, 12, 0, 0, 0, time.UTC)
	for _, want := range []string{"2027-03-13T14:15:00Z", "2027-03-14T00:45:00Z", "2027-03-14T13:15:00Z"} {
		next, err := s.NextAfter(at)
		if err != nil || next.UTC().Format(time.RFC3339) != want {
			t.Fatalf("want %s, got %v (%v)", want, next, err)
		}
		at = next
	}
	for _, invalid := range []Schedule{
		{DailyTimes: []string{"08:15"}},
		{DailyTimes: []string{"08:15", "08:15"}},
		{DailyTimes: []string{"08:15", "25:00"}},
		{DailyTimes: s.DailyTimes, At: &at},
		{DailyTimes: s.DailyTimes, Cron: "0 8 * * *"},
		{DailyTimes: s.DailyTimes, Timezone: "invalid"},
	} {
		if _, err := invalid.NextAfter(at); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
}
