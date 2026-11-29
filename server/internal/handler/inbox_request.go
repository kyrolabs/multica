package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// closedWithoutAnswerNote is the reply "Close without answer" leaves in a
// mention's thread, so whoever asked knows no answer is coming.
const closedWithoutAnswerNote = "Closed without an answer."

// CloseInboxRequest is "Close without answer" on one of the caller's open
// requests. On a mention made in a comment it also posts a short note in that
// comment's thread. The request closes first, so the note does not count as
// the answer.
func (h *Handler) CloseInboxRequest(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.loadInboxItemForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID := requestUserID(r)
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	item, err := qtx.CloseInboxRequest(r.Context(), db.CloseInboxRequestParams{
		ID: prev.ID, WorkspaceID: prev.WorkspaceID, RecipientID: parseUUID(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "not an open request")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return
	}

	var note *db.Comment
	if parent, ok := h.requestComment(r, qtx, item); ok {
		created, err := qtx.CreateComment(r.Context(), db.CreateCommentParams{
			ID:          dbid.NewV7(),
			IssueID:     parent.IssueID,
			WorkspaceID: parent.WorkspaceID,
			AuthorType:  "member",
			AuthorID:    parseUUID(userID),
			Content:     closedWithoutAnswerNote,
			Type:        "comment",
			ParentID:    parent.ID,
		})
		if err != nil {
			slog.Warn("close request: note failed", append(logger.RequestAttrs(r), "error", err, "item_id", uuidToString(item.ID))...)
			writeError(w, http.StatusInternalServerError, "failed to close request")
			return
		}
		c := created.Comment()
		note = &c
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return
	}

	workspaceID := uuidToString(item.WorkspaceID)
	if note != nil {
		payload := map[string]any{"comment": commentToResponse(*note, nil, nil)}
		if issue, err := h.Queries.GetIssue(r.Context(), note.IssueID); err == nil {
			payload["issue_title"] = issue.Title
			payload["issue_status"] = issue.Status
			payload["issue_assignee_type"] = textToPtr(issue.AssigneeType)
			payload["issue_assignee_id"] = uuidToPtr(issue.AssigneeID)
		}
		h.publish(protocol.EventCommentCreated, workspaceID, "member", userID, payload)
	}
	h.publish(protocol.EventInboxRequestChanged, workspaceID, "member", userID, map[string]any{
		"recipient_id": userID,
		"item_id":      uuidToString(item.ID),
	})
	writeJSON(w, http.StatusOK, h.enrichInboxResponse(r.Context(), inboxToResponse(item), item.IssueID))
}

// openRequestCount is how many open requests a bulk archive left in the
// caller's inbox. A failed count reports none: the archive itself succeeded.
// Rows in projects the caller cannot see are not counted, as the list leaves
// them out.
func (h *Handler) openRequestCount(r *http.Request, workspaceID pgtype.UUID, userID string) int64 {
	hidden, err := h.hiddenProjects(r, uuidToString(workspaceID))
	if err != nil {
		slog.Warn("inbox: resolve project access for the open request count failed", "error", err)
		return 0
	}
	n, err := h.Queries.CountOpenInboxRequests(r.Context(), db.CountOpenInboxRequestsParams{
		WorkspaceID: workspaceID, RecipientID: parseUUID(userID), HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		slog.Warn("inbox: count open requests failed", "error", err)
		return 0
	}
	return n
}

// requestComment is the comment a mention request was raised in, when it
// still exists on the request's issue.
func (h *Handler) requestComment(r *http.Request, q *db.Queries, item db.InboxItem) (db.Comment, bool) {
	if item.Type != "mentioned" || !item.IssueID.Valid {
		return db.Comment{}, false
	}
	var d struct {
		CommentID string `json:"comment_id"`
	}
	if json.Unmarshal(item.Details, &d) != nil || d.CommentID == "" {
		return db.Comment{}, false
	}
	var id pgtype.UUID
	if id.Scan(d.CommentID) != nil {
		return db.Comment{}, false
	}
	c, err := q.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{ID: id, WorkspaceID: item.WorkspaceID})
	if err != nil || c.IssueID != item.IssueID {
		return db.Comment{}, false
	}
	return c, true
}
