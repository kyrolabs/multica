-- Lists an issue's decisions and finds the one a comment carries.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_decision_issue
    ON issue_decision (issue_id, created_at);
