package scheduler

import (
	"context"
	"testing"
	"time"
)

func planTrigger(t *testing.T, cron, tz string, latest LatestPlanInfo, now time.Time) []time.Time {
	t.Helper()
	cache := newAutopilotScheduleCache()
	cache.replace(map[string]autopilotTriggerConfig{
		"trigger": {TriggerID: "trigger", CronExpression: cron, Timezone: tz},
	})
	plans, err := autopilotPlansForScope(cache)(
		context.Background(), Scope{Kind: ScopeKindAutopilotTrigger, ID: "trigger"}, now, latest,
	)
	if err != nil {
		t.Fatalf("plans hook: %v", err)
	}
	return plans
}

// A weekly slot that passed while the server was down is planned once on
// restart so the handler records it as missed; it is not dispatched, and the
// next weekly slot fires normally.
func TestAutopilotPlansForScopeRecordsMissedWeeklySlot(t *testing.T) {
	const cron, tz = "0 9 * * 1", "Europe/Paris"
	lastFire := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	missed := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	restart := time.Date(2026, 12, 28, 20, 8, 30, 0, time.UTC)

	plans := planTrigger(t, cron, tz, LatestPlanInfo{Found: true, PlanTime: lastFire, Status: "SUCCESS"}, restart)
	if len(plans) != 1 || !plans[0].Equal(missed) {
		t.Fatalf("restart tick: plans = %v, want [%s]", plans, missed.Format(time.RFC3339))
	}
	if !isAutopilotScheduleMissed(plans[0], 1, restart) {
		t.Fatalf("a slot 12h old must be recorded as missed, not dispatched")
	}
	if isAutopilotScheduleMissed(plans[0], 2, restart) {
		t.Fatalf("a retry keeps the dispatch path")
	}

	// Once the missed slot is stored, later ticks stay quiet until the next slot.
	if plans := planTrigger(t, cron, tz, LatestPlanInfo{Found: true, PlanTime: missed, Status: "SUCCESS"}, restart.Add(time.Minute)); len(plans) != 0 {
		t.Fatalf("tick after the missed record: plans = %v, want none", plans)
	}
	next := time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC)
	nextTick := next.Add(20 * time.Second)
	plans = planTrigger(t, cron, tz, LatestPlanInfo{Found: true, PlanTime: missed, Status: "SUCCESS"}, nextTick)
	if len(plans) != 1 || !plans[0].Equal(next) || isAutopilotScheduleMissed(plans[0], 1, nextTick) {
		t.Fatalf("next weekly slot: plans = %v, want [%s] dispatched", plans, next.Format(time.RFC3339))
	}
}

// After an outage an hourly trigger records its latest missed slot and still
// fires the slot that is due now, in that order.
func TestAutopilotPlansForScopeMissedAndDueSlots(t *testing.T) {
	lastFire := time.Date(2026, 12, 28, 6, 10, 0, 0, time.UTC)
	now := time.Date(2026, 12, 28, 20, 12, 0, 0, time.UTC)
	wantMissed := time.Date(2026, 12, 28, 19, 10, 0, 0, time.UTC)
	wantDue := time.Date(2026, 12, 28, 20, 10, 0, 0, time.UTC)

	plans := planTrigger(t, "10 * * * *", "UTC", LatestPlanInfo{Found: true, PlanTime: lastFire, Status: "SUCCESS"}, now)
	if len(plans) != 2 || !plans[0].Equal(wantMissed) || !plans[1].Equal(wantDue) {
		t.Fatalf("plans = %v, want [%s %s]", plans, wantMissed.Format(time.RFC3339), wantDue.Format(time.RFC3339))
	}
	if !isAutopilotScheduleMissed(plans[0], 1, now) || isAutopilotScheduleMissed(plans[1], 1, now) {
		t.Fatalf("first plan must be missed, second dispatched")
	}
}

// A trigger that never fired stays quiet for a stale slot (WS-1465), and a
// healthy trigger produces no missed plan.
func TestAutopilotPlansForScopeNoMissedPlanWithoutHistoryOrGap(t *testing.T) {
	now := time.Date(2026, 12, 28, 20, 8, 30, 0, time.UTC)
	if plans := planTrigger(t, "0 9 * * 1", "Europe/Paris", LatestPlanInfo{}, now); len(plans) != 0 {
		t.Fatalf("never-fired trigger: plans = %v, want none", plans)
	}
	onTime := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	if plans := planTrigger(t, "0 * * * *", "UTC", LatestPlanInfo{Found: true, PlanTime: onTime, Status: "SUCCESS"}, now); len(plans) != 0 {
		t.Fatalf("healthy trigger: plans = %v, want none", plans)
	}
}
