package handler

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// kyro_003 applies the run-time close rules to the requests open when it
// runs: only a comment the recipient typed answers, so a close note, a
// decision's option reply and a comment written in an agent task answer
// nothing; done issues close; and an old notification closes only when it
// plainly asks its recipient nothing. It runs in a transaction that is rolled
// back, since it reads every workspace's rows.
func TestRequestCloseRulesMigration(t *testing.T) {
	f := newRequestFixture(t)
	ctx := context.Background()
	sql, err := os.ReadFile("../../migrations/kyro_003_inbox_request_close_rules.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ws, me, asker := f.workspaceID, testUserID, uuid.NewString()
	dbfx.Cleanup(t, `DELETE FROM issue_decision WHERE workspace_id = $1`, ws)
	at := func(minutes int) time.Time { return time.Now().Add(time.Duration(minutes) * time.Minute) }
	issue := func(status string) string {
		return dbfx.Issue(t, "Close rules "+status, testutil.Cols{"workspace_id": ws, "status": status})
	}
	comment := func(issueID, author, content string, parent any, when time.Time, extra testutil.Cols) string {
		cols := testutil.Cols{"issue_id": issueID, "workspace_id": ws, "author_type": "member", "author_id": author,
			"content": content, "type": "comment", "created_at": when}
		if parent != nil {
			cols["parent_id"] = parent
		}
		for k, v := range extra {
			cols[k] = v
		}
		return dbfx.Insert(t, "comment", cols)
	}
	request := func(issueID, commentID, body string, when time.Time) string {
		return dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": ws, "recipient_type": "member", "recipient_id": me, "type": "mentioned", "severity": "info",
			"issue_id": issueID, "title": "q", "body": body, "request_state": "open", "created_at": when,
			"details": `{"mention_via":"member","comment_id":"` + commentID + `"}`,
		})
	}
	decision := func(issueID, commentID, state string, asked time.Time, closed any) string {
		id := uuid.NewString()
		dbfx.Insert(t, "issue_decision", testutil.Cols{
			"id": id, "workspace_id": ws, "issue_id": issueID, "comment_id": commentID, "asker_type": "agent",
			"asker_id": asker, "recipient_id": me, "question": "q?", "state": state, "created_at": asked, "closed_at": closed,
		})
		return id
	}
	mention := "[@me](mention://member/" + me + ")"

	// Two requests on one issue; closing the first left its note in its thread.
	siblings := issue("todo")
	q1 := comment(siblings, asker, mention+" first?", nil, at(-60), nil)
	q2 := comment(siblings, asker, mention+" second?", nil, at(-50), nil)
	request(siblings, q1, "", at(-60))
	sibling := request(siblings, q2, "", at(-50))
	comment(siblings, me, "Closed without an answer.", q1, at(-40), nil)

	// Two decisions; an option button answered the first, in the transaction
	// that wrote its reply.
	decisions := issue("todo")
	dq1 := comment(decisions, asker, mention+" A or B?", nil, at(-60), nil)
	dq2 := comment(decisions, asker, mention+" C or D?", nil, at(-50), nil)
	optionAt := at(-40)
	decision(decisions, dq1, "answered", at(-60), optionAt)
	openDecision := decision(decisions, dq2, "open", at(-50), nil)
	request(decisions, dq1, "", at(-60))
	openDecisionRow := request(decisions, dq2, "", at(-50))
	comment(decisions, me, "A", dq1, optionAt, nil)

	// A comment written in an agent task, and one typed later on another issue.
	agentTask := issue("todo")
	aq := comment(agentTask, asker, mention+" ship?", nil, at(-60), nil)
	agentRow := request(agentTask, aq, "", at(-60))
	comment(agentTask, me, "shipped", nil, at(-30), testutil.Cols{"source_task_id": uuid.NewString()})
	typed := issue("todo")
	tq := comment(typed, asker, mention+" approve?", nil, at(-60), nil)
	typedRow := request(typed, tq, "", at(-60))
	comment(typed, me, "Approved", nil, at(-30), nil)

	// A done issue.
	done := issue("done")
	xq := comment(done, asker, mention+" still needed?", nil, at(-60), nil)
	doneDecision := decision(done, xq, "open", at(-60), nil)
	doneRow := request(done, xq, "", at(-60))

	// Old notifications, from before request tracking.
	old := issue("todo")
	long := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	legacy := func(content string) string {
		return request(old, comment(old, asker, content, nil, long, nil), content, long)
	}
	report := legacy(mention + " done. Logs: https://example.com/run?id=42 for the output.")
	afterMention := legacy(mention + "\n\nCan you approve the release?")
	fullWidth := legacy(mention + " 承認しますか？")
	namesNobody := legacy("Status: all green.")

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("kyro_003: %v", err)
	}
	state := func(table, id string) (s, answer string) {
		col, ans := "request_state", "request_answer"
		if table == "issue_decision" {
			col, ans = "state", "answer"
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(`+col+`, ''), COALESCE(`+ans+`, '') FROM `+table+` WHERE id = $1`, id).Scan(&s, &answer); err != nil {
			t.Fatal(err)
		}
		return s, answer
	}
	for name, c := range map[string]struct{ table, id, want string }{
		"sibling of a closed request":  {"inbox_item", sibling, "open"},
		"sibling decision":             {"issue_decision", openDecision, "open"},
		"sibling decision's request":   {"inbox_item", openDecisionRow, "open"},
		"answered in an agent task":    {"inbox_item", agentRow, "open"},
		"answered by a typed comment":  {"inbox_item", typedRow, "answered"},
		"decision on a done issue":     {"issue_decision", doneDecision, "withdrawn"},
		"request on a done issue":      {"inbox_item", doneRow, "closed"},
		"old report with a link query": {"inbox_item", report, "closed"},
		"old question after a mention": {"inbox_item", afterMention, "open"},
		"old question with ？":          {"inbox_item", fullWidth, "open"},
		"old row that names no one":    {"inbox_item", namesNobody, "open"},
	} {
		if got, _ := state(c.table, c.id); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if _, answer := state("inbox_item", typedRow); answer != "Approved" {
		t.Errorf("typed answer = %q, want %q", answer, "Approved")
	}
}
