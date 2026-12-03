package inbox

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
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

// Answer marks as answered the author's mention request on the one question
// their comment commentID replies to: the nearest comment above it that asks
// them something (reply_request_comment_id), when that request is open. Their
// other open requests on the issue stay open. Later comments, an agent's
// thanks included, do not reopen an answered request.
func Answer(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, authorID, commentID pgtype.UUID, content string) error {
	rows, err := queries.AnswerInboxRequests(ctx, db.AnswerInboxRequestsParams{
		WorkspaceID: workspaceID,
		RecipientID: authorID,
		IssueID:     issueID,
		CommentID:   commentID,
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

// ForgetComment deletes the mention rows commentID wrote for members it no
// longer mentions: all of them once it is deleted, or those an edit dropped.
// keep lists the members it still mentions.
func ForgetComment(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, commentID pgtype.UUID, keep []pgtype.UUID) error {
	if keep == nil {
		keep = []pgtype.UUID{}
	}
	rows, err := queries.DeleteInboxMentionsForComment(ctx, db.DeleteInboxMentionsForCommentParams{
		WorkspaceID: workspaceID, IssueID: issueID, CommentID: util.UUIDToString(commentID), KeepRecipientIds: keep,
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		publish(pub, events.Event{
			Type:        protocol.EventInboxDeleted,
			WorkspaceID: util.UUIDToString(workspaceID),
			ActorType:   "system",
			Payload: map[string]any{
				"item_id":      util.UUIDToString(r.ID),
				"recipient_id": util.UUIDToString(r.RecipientID),
				"count":        1,
			},
		})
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

// TxBeginner starts the transaction CloseIssue writes in (a *pgxpool.Pool).
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// CloseIssue closes the open mention requests of an issue that reached one of
// terminalStatusKeys and withdraws its open structured decisions, in one
// transaction under the issue's row lock (lock order issue, decision, inbox
// row): a reopen waits for it or runs first, so a withdrawn decision never
// keeps an open request. Events go out after commit.
func CloseIssue(ctx context.Context, pool TxBeginner, queries *db.Queries, pub Publisher, workspaceID, issueID pgtype.UUID, terminalStatusKeys []string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := queries.WithTx(tx)
	if _, err := qtx.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: issueID, WorkspaceID: workspaceID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // deleted meanwhile, with its requests
		}
		return err
	}
	if _, err := qtx.WithdrawIssueDecisionsOnClosedIssue(ctx, db.WithdrawIssueDecisionsOnClosedIssueParams{
		WorkspaceID: workspaceID, IssueID: issueID, TerminalStatusKeys: terminalStatusKeys,
	}); err != nil {
		return err
	}
	rows, err := qtx.CloseInboxIssueRequests(ctx, db.CloseInboxIssueRequestsParams{
		WorkspaceID: workspaceID, IssueID: issueID, TerminalStatusKeys: terminalStatusKeys,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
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
