-- Fork-only migration (kyrolabs/multica), KYRO-363. A mention in a comment
-- with a line that reads only "No reply needed" is an information notice,
-- such as the notice an agent posts before an email send: it opens no request
-- (inbox.IsRequest). The open requests written before this rule for notices,
-- which said "No reply needed" anywhere in the text (11 rows, checked by
-- hand), become the same plain mention rows a new notice writes: no
-- request_state, with the notice detail. They leave "Needs you" and stay in "Updates". A structured
-- decision is never a notice.
UPDATE inbox_item i
SET request_state = NULL, request_closed_at = NULL,
    details = i.details || '{"notice": "true"}'::jsonb
FROM comment c
WHERE i.type = 'mentioned' AND i.recipient_type = 'member' AND i.request_state = 'open'
  AND c.id::text = i.details->>'comment_id' AND c.issue_id = i.issue_id
  AND c.content ILIKE '%no reply needed%'
  AND NOT EXISTS (SELECT 1 FROM issue_decision d WHERE d.comment_id = c.id);
