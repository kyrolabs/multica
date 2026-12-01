-- Structured decisions (fork-only, KYRO-86). A decision rides on the comment
-- that asks it; that comment's mention row is its inbox request. Each close
-- query only moves a decision out of 'open', so the first answer wins.

-- name: CreateIssueDecision :one
INSERT INTO issue_decision (
    id, workspace_id, issue_id, comment_id, asker_type, asker_id, recipient_id, question, options, pick
) VALUES (
    sqlc.arg('id'), sqlc.arg('workspace_id'), sqlc.arg('issue_id'), sqlc.arg('comment_id'),
    sqlc.arg('asker_type'), sqlc.arg('asker_id'), sqlc.arg('recipient_id'),
    sqlc.arg('question'), sqlc.arg('options')::text[], sqlc.narg('pick')
)
RETURNING *;

-- name: GetIssueDecision :one
SELECT * FROM issue_decision
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id') AND issue_id = sqlc.arg('issue_id');

-- name: GetIssueDecisionByComment :one
-- The decision a comment asks of recipient_id: what an inbox request of
-- theirs on that comment is, and what an Idempotency-Key replay of an ask
-- reads back. Another member mentioned in the same comment has a plain
-- mention, not this decision.
SELECT * FROM issue_decision
WHERE workspace_id = sqlc.arg('workspace_id') AND comment_id = sqlc.arg('comment_id')
  AND recipient_id = sqlc.arg('recipient_id');

-- name: LockIssueDecisionForComment :many
-- Locks the decision a comment asks of recipient_id before its inbox request
-- is written. Every path takes the decision first, then the request, so a
-- concurrent answer and withdrawal queue instead of deadlocking.
SELECT id FROM issue_decision
WHERE workspace_id = sqlc.arg('workspace_id') AND comment_id = sqlc.arg('comment_id')
  AND recipient_id = sqlc.arg('recipient_id')
FOR UPDATE;

-- name: ListIssueDecisions :many
-- An issue's decisions, oldest first; state '' lists every state.
SELECT * FROM issue_decision
WHERE workspace_id = sqlc.arg('workspace_id') AND issue_id = sqlc.arg('issue_id')
  AND (sqlc.arg('state')::text = '' OR state = sqlc.arg('state')::text)
ORDER BY created_at ASC, id ASC;

-- name: AnswerIssueDecision :one
-- The recipient picked an option (answer_option) or answered in free text.
UPDATE issue_decision SET state = 'answered', answer_option = sqlc.narg('answer_option'),
       answer = sqlc.arg('answer')::text, closed_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND recipient_id = sqlc.arg('recipient_id') AND state = 'open'
RETURNING *;

-- name: AnswerInboxRequestsForComments :many
-- The recipient's open request for the decision a reply just answered.
UPDATE inbox_item SET request_state = 'answered',
       request_answer = sqlc.arg('answer')::text,
       request_closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND type = 'mentioned' AND request_state = 'open'
  AND details->>'comment_id' = ANY(sqlc.arg('comment_ids')::text[])
RETURNING id, recipient_id;

-- name: DeclineIssueDecisionsInThreadForRecipient :many
-- The recipient resolved the thread: their open decisions asked in it are
-- declined, as KYRO-90 closes the mention requests of a resolved thread.
UPDATE issue_decision d SET state = 'declined', closed_at = now()
WHERE d.workspace_id = sqlc.arg('workspace_id') AND d.issue_id = sqlc.arg('issue_id')
  AND d.recipient_id = sqlc.arg('recipient_id') AND d.state = 'open'
  AND comment_thread_root_id(d.comment_id) = comment_thread_root_id(sqlc.arg('comment_id')::uuid)
RETURNING *;

-- name: DeclineIssueDecisionsForComment :many
-- "Close without answer" on the recipient's request for the decision's comment.
UPDATE issue_decision SET state = 'declined', closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id') AND comment_id = sqlc.arg('comment_id')
  AND recipient_id = sqlc.arg('recipient_id') AND state = 'open'
RETURNING *;

-- name: WithdrawIssueDecision :one
-- The asker takes the question back.
UPDATE issue_decision SET state = 'withdrawn', closed_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND asker_type = sqlc.arg('asker_type') AND asker_id = sqlc.arg('asker_id') AND state = 'open'
RETURNING *;

-- name: CloseInboxRequestsForComment :many
-- A withdrawn decision closes the recipient's open request for its comment.
UPDATE inbox_item SET request_state = 'closed', request_closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND type = 'mentioned' AND request_state = 'open'
  AND details->>'comment_id' = sqlc.arg('comment_id')::text
RETURNING id, recipient_id;

-- name: GetOpenInboxRequestForComment :one
-- The recipient's open request for a decision's comment, if any.
SELECT * FROM inbox_item
WHERE workspace_id = sqlc.arg('workspace_id')
  AND recipient_type = 'member' AND recipient_id = sqlc.arg('recipient_id')
  AND type = 'mentioned' AND request_state = 'open'
  AND details->>'comment_id' = sqlc.arg('comment_id')::text
ORDER BY created_at DESC
LIMIT 1;

-- name: WithdrawIssueDecisionsForComment :many
-- The decision's comment was deleted: the question is gone, so it is withdrawn.
UPDATE issue_decision SET state = 'withdrawn', closed_at = now()
WHERE workspace_id = sqlc.arg('workspace_id') AND comment_id = sqlc.arg('comment_id') AND state = 'open'
RETURNING *;

-- name: LockOpenIssueDecisionsForRecipient :many
-- The recipient's open decisions on an issue asked before asked_before,
-- locked, oldest first. With reply_id, only the decision asked in the one
-- comment that reply answers: target_comment_id when the reply was sent from
-- that request's card, else the nearest question above the reply
-- (reply_request_comment_id). Without reply_id, every one (an answer given
-- elsewhere for the whole issue).
SELECT * FROM issue_decision
WHERE workspace_id = sqlc.arg('workspace_id') AND issue_id = sqlc.arg('issue_id')
  AND recipient_id = sqlc.arg('recipient_id') AND state = 'open'
  AND created_at < sqlc.arg('asked_before')::timestamptz
  AND (sqlc.narg('reply_id')::uuid IS NULL
       OR comment_id = COALESCE(sqlc.narg('target_comment_id')::uuid,
                                reply_request_comment_id(sqlc.narg('reply_id')::uuid, sqlc.arg('recipient_id'))))
ORDER BY created_at, id
FOR UPDATE;

-- name: WithdrawIssueDecisionsOnClosedIssue :many
-- The issue reached a terminal status: its open decisions are withdrawn, as
-- their requests close (CloseInboxIssueRequests).
UPDATE issue_decision d SET state = 'withdrawn', closed_at = now()
FROM issue iss
WHERE iss.id = d.issue_id
  AND d.workspace_id = sqlc.arg('workspace_id') AND d.issue_id = sqlc.arg('issue_id')
  AND d.state = 'open'
  AND iss.status = ANY(sqlc.arg('terminal_status_keys')::text[])
RETURNING d.id;
