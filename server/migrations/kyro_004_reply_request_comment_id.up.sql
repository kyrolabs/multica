-- Fork-only migration (kyrolabs/multica), KYRO-338. The comment that holds the
-- question a member's reply answers: the nearest comment above the reply (its
-- parent, then the parent's parent, up to the top of the thread) that asks
-- that member something, as a mention request or a structured decision. NULL
-- when no comment above the reply asks them anything.
--
-- A reply answers only this one question (AnswerInboxRequests,
-- LockOpenIssueDecisionsForRecipient). The nearest question counts even when
-- it is already answered or closed, so a later reply under it answers nothing
-- further up. Stops on a cycle, as comment_thread_root_id does.
CREATE FUNCTION reply_request_comment_id(reply_id uuid, recipient_id uuid) RETURNS uuid
LANGUAGE sql STABLE STRICT AS $$
    WITH RECURSIVE above AS (
        SELECT c.parent_id AS id, c.issue_id, 1 AS depth, ARRAY[c.id] AS path
        FROM comment c WHERE c.id = $1
        UNION ALL
        SELECT p.parent_id, p.issue_id, a.depth + 1, a.path || p.id
        FROM above a JOIN comment p ON p.id = a.id AND p.issue_id = a.issue_id
        WHERE NOT p.id = ANY(a.path)
    )
    SELECT a.id FROM above a
    WHERE a.id IS NOT NULL
      AND (EXISTS (SELECT 1 FROM inbox_item i
                   WHERE i.issue_id = a.issue_id
                     AND i.recipient_type = 'member' AND i.recipient_id = $2
                     AND i.type = 'mentioned' AND i.request_state IS NOT NULL
                     AND i.details->>'comment_id' = a.id::text)
           OR EXISTS (SELECT 1 FROM issue_decision d
                      WHERE d.comment_id = a.id AND d.recipient_id = $2))
    ORDER BY a.depth
    LIMIT 1
$$;
