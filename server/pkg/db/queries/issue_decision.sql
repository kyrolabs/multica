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

-- name: NearestIssueDecisionForReply :one
-- The question a reply by recipient_id answers: the decision asked of them
-- whose comment is the reply's nearest ancestor, in any state. A reply under
-- a follow-up question belongs to the follow-up, not to the question above
-- it, even once the follow-up is answered.
WITH RECURSIVE ancestors AS (
    SELECT c.parent_id AS id, 1 AS depth FROM comment c
    WHERE c.id = sqlc.arg('comment_id')::uuid AND c.workspace_id = sqlc.arg('workspace_id')
    UNION ALL
    SELECT c.parent_id, a.depth + 1 FROM comment c JOIN ancestors a ON c.id = a.id
    WHERE c.parent_id IS NOT NULL AND a.depth < 256
)
SELECT d.* FROM issue_decision d
JOIN ancestors a ON a.id = d.comment_id
WHERE d.workspace_id = sqlc.arg('workspace_id') AND d.recipient_id = sqlc.arg('recipient_id')
ORDER BY a.depth ASC
LIMIT 1;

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

-- name: ListDecisionRecipientsForComment :many
-- Who a comment asks a decision of: the ask wrote their inbox row in the
-- comment's transaction, so the mention fanout skips them.
SELECT recipient_id FROM issue_decision
WHERE workspace_id = sqlc.arg('workspace_id') AND comment_id = sqlc.arg('comment_id');
