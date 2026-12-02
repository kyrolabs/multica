-- Fork-only migration (kyrolabs/multica), KYRO-355. A member's reply in a
-- thread answers the nearest question above it as the thread shows it: the
-- latest comment of the reply's thread, written before the reply, that asks
-- that member something (a mention request or a structured decision). NULL
-- when no earlier comment of the thread asks them anything.
--
-- KYRO-338 walked only the reply's parent chain. A reply typed in the
-- thread's reply box has the thread's first comment as its parent, so a
-- question posted as a reply in that thread was never above it in that
-- chain, and the reply answered nothing.
--
-- The reply still answers only this one question (AnswerInboxRequests,
-- LockOpenIssueDecisionsForRecipient), and the nearest question counts even
-- when it is already answered or closed, so a later reply answers nothing
-- further up. Stops on a cycle, as comment_thread_root_id does.
CREATE OR REPLACE FUNCTION reply_request_comment_id(reply_id uuid, recipient_id uuid) RETURNS uuid
LANGUAGE sql STABLE STRICT AS $$
    WITH RECURSIVE reply AS (
        SELECT c.id, c.issue_id, c.created_at, comment_thread_root_id(c.id) AS root_id
        FROM comment c WHERE c.id = $1
    ), thread AS (
        SELECT c.id, ARRAY[c.id] AS path
        FROM reply r JOIN comment c ON c.id = r.root_id AND c.issue_id = r.issue_id
        UNION ALL
        SELECT c.id, t.path || c.id
        FROM thread t JOIN comment c ON c.parent_id = t.id
        JOIN reply r ON c.issue_id = r.issue_id
        WHERE NOT c.id = ANY(t.path)
    )
    SELECT c.id FROM thread t
    JOIN comment c ON c.id = t.id
    JOIN reply r ON (c.created_at, c.id) < (r.created_at, r.id)
    WHERE EXISTS (SELECT 1 FROM inbox_item i
                  WHERE i.issue_id = c.issue_id
                    AND i.recipient_type = 'member' AND i.recipient_id = $2
                    AND i.type = 'mentioned' AND i.request_state IS NOT NULL
                    AND i.details->>'comment_id' = c.id::text)
       OR EXISTS (SELECT 1 FROM issue_decision d
                  WHERE d.comment_id = c.id AND d.recipient_id = $2)
    ORDER BY c.created_at DESC, c.id DESC
    LIMIT 1
$$;
