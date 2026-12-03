-- Fork-only migration (kyrolabs/multica), KYRO-369. A deleted comment now
-- takes back the mention rows it wrote (inbox.ForgetComment). Rows written
-- before that rule for comments already deleted, removed or tombstoned, are
-- closed and archived: their question no longer exists, so they leave
-- "Needs you" and the inbox. The row of a structured decision follows its
-- decision and is left as is.
UPDATE inbox_item i
SET request_state = CASE WHEN i.request_state = 'open' THEN 'closed' ELSE i.request_state END,
    request_closed_at = CASE WHEN i.request_state = 'open' THEN now() ELSE i.request_closed_at END,
    archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE i.type = 'mentioned' AND i.archived = false
  AND NULLIF(i.details->>'comment_id', '') IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM comment c
                  WHERE c.id::text = i.details->>'comment_id' AND c.deleted_at IS NULL)
  AND NOT EXISTS (SELECT 1 FROM issue_decision d
                  WHERE d.comment_id::text = i.details->>'comment_id');
