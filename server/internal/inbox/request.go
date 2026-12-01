package inbox

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// AnswerLimit caps, in characters, the part of a reply kept as a request's
// answer. The row shows it on one line; the full reply stays in the thread.
const AnswerLimit = 280

// requestState is the request_state a new row starts with: open for a
// request to a member, none otherwise.
func requestState(p db.CreateInboxItemParams) pgtype.Text {
	if p.RecipientType != "member" || !IsRequest(p.Type, p.Details) {
		return pgtype.Text{}
	}
	return pgtype.Text{String: RequestOpen, Valid: true}
}

// IsOpenRequest reports whether the row waits for its recipient's answer.
func IsOpenRequest(item db.InboxItem) bool {
	return item.RequestState.Valid && item.RequestState.String == RequestOpen
}

// OwnRow reports whether the row is listed on its own rather than in its
// issue's group: an open request, so a second question on the issue is a
// second row, and an answered one, so a later update cannot hide the answer.
// The issue-level archive and delete leave such a row; only acting on the row
// itself takes it.
func OwnRow(item db.InboxItem) bool {
	return item.RequestState.Valid && (item.RequestState.String == RequestOpen || item.RequestState.String == RequestAnswered)
}

// Answer marks the author's open mention requests on the issue as answered
// by their comment, wherever it sits on the issue. Later comments, an agent's
// thanks included, do not reopen them: only a new request is open.
func Answer(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, authorID pgtype.UUID, content string) error {
	rows, err := queries.AnswerInboxRequests(ctx, db.AnswerInboxRequestsParams{
		WorkspaceID: workspaceID,
		RecipientID: authorID,
		IssueID:     issueID,
		Answer:      answerText(content),
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publishRequestChanged(pub, workspaceID, r.RecipientID, r.ID)
	}
	return nil
}

// CloseThread closes the open mention requests raised in the thread of
// commentID, which was just resolved.
func CloseThread(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, commentID pgtype.UUID) error {
	rows, err := queries.CloseInboxThreadRequests(ctx, db.CloseInboxThreadRequestsParams{
		WorkspaceID: workspaceID, IssueID: issueID, CommentID: commentID,
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publishRequestChanged(pub, workspaceID, r.RecipientID, r.ID)
	}
	return nil
}

// CloseAssignments closes the issue's open assignment requests whose
// recipient no longer holds the issue, or whose issue reached one of
// terminalStatusKeys.
func CloseAssignments(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID pgtype.UUID, terminalStatusKeys []string) error {
	rows, err := queries.CloseInboxAssignmentRequests(ctx, db.CloseInboxAssignmentRequestsParams{
		WorkspaceID: workspaceID, IssueID: issueID, TerminalStatusKeys: terminalStatusKeys,
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publishRequestChanged(pub, workspaceID, r.RecipientID, r.ID)
	}
	return nil
}

// CloseIssue closes the open mention requests of an issue that reached one of
// terminalStatusKeys, and withdraws its open structured decisions first: a
// decision is always written before its request.
func CloseIssue(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID pgtype.UUID, terminalStatusKeys []string) error {
	if _, err := queries.WithdrawIssueDecisionsOnClosedIssue(ctx, db.WithdrawIssueDecisionsOnClosedIssueParams{
		WorkspaceID: workspaceID, IssueID: issueID, TerminalStatusKeys: terminalStatusKeys,
	}); err != nil {
		return err
	}
	rows, err := queries.CloseInboxIssueRequests(ctx, db.CloseInboxIssueRequestsParams{
		WorkspaceID: workspaceID, IssueID: issueID, TerminalStatusKeys: terminalStatusKeys,
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publishRequestChanged(pub, workspaceID, r.RecipientID, r.ID)
	}
	return nil
}

// CloseAppRequest closes the open requests for an app request that stopped
// pending.
func CloseAppRequest(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, requestID pgtype.UUID) error {
	rows, err := queries.CloseAppRequestInbox(ctx, db.CloseAppRequestInboxParams{
		WorkspaceID: workspaceID, RequestID: util.UUIDToString(requestID),
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publishRequestChanged(pub, workspaceID, r.RecipientID, r.ID)
	}
	return nil
}

// AnswerText is the part of a reply kept as a request's answer.
func AnswerText(content string) string {
	return answerText(content)
}

func answerText(content string) string {
	text := strings.Join(strings.Fields(content), " ")
	if utf8.RuneCountInString(text) <= AnswerLimit {
		return text
	}
	return string([]rune(text)[:AnswerLimit-1]) + "…"
}

func publishRequestChanged(pub Publisher, workspaceID, recipientID, itemID pgtype.UUID) {
	publish(pub, events.Event{
		Type:        protocol.EventInboxRequestChanged,
		WorkspaceID: util.UUIDToString(workspaceID),
		ActorType:   "system",
		Payload: map[string]any{
			"recipient_id": util.UUIDToString(recipientID),
			"item_id":      util.UUIDToString(itemID),
		},
	})
}
