-- Fork-only migration (kyrolabs/multica). The ids of the comments a comment
-- replies to: its parent, the parent's parent, up to the top of its thread.
-- Empty for a top-level comment. A member's reply answers only the open
-- requests raised in one of these comments (AnswerInboxRequests,
-- LockOpenIssueDecisionsForRecipient). Stops on a cycle, as
-- comment_thread_root_id does.
CREATE FUNCTION comment_ancestor_ids(reply_id uuid) RETURNS uuid[]
LANGUAGE sql STABLE STRICT AS $$
    WITH RECURSIVE ancestors AS (
        SELECT c.parent_id AS id, c.issue_id, ARRAY[c.id] AS path
        FROM comment c WHERE c.id = reply_id
        UNION ALL
        SELECT p.parent_id, p.issue_id, a.path || p.id
        FROM ancestors a JOIN comment p ON p.id = a.id AND p.issue_id = a.issue_id
        WHERE NOT p.id = ANY(a.path)
    )
    SELECT COALESCE(array_agg(id) FILTER (WHERE id IS NOT NULL), '{}'::uuid[]) FROM ancestors
$$;
