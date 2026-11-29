-- Fork-only migration (kyrolabs/multica, KYRO-86). The "kyro_" stem has no
-- numeric prefix, so it never collides with an upstream number: the numeric
-- prefix lint and scripts/check-migration-numbers.mjs skip it, the runner keys
-- it by its full stem, and it sorts after every numbered file. Never rename it
-- once applied.
--
-- A structured decision an agent or member asks a member on an issue: one
-- question, up to 2 options, the asker's pick (1-based index into options).
-- comment_id is the issue comment that carries the question; its mention row
-- in the recipient's inbox is the decision's open request (inbox_item
-- details->>'comment_id'), so the inbox archive lock and close rules apply to
-- it unchanged. state moves once out of 'open': 'answered' (answer_option is
-- the chosen option, or NULL for a free-text reply), 'declined' (closed
-- without an answer) or 'withdrawn' (by the asker).
--
-- No foreign keys (repo rule): issue and workspace deletion remove these rows
-- explicitly. The issue index is built concurrently in kyro_002.
CREATE TABLE IF NOT EXISTS issue_decision (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    comment_id UUID NOT NULL,
    asker_type TEXT NOT NULL CHECK (asker_type IN ('member', 'agent')),
    asker_id UUID NOT NULL,
    recipient_id UUID NOT NULL,
    question TEXT NOT NULL,
    options TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(options) <= 2),
    pick SMALLINT CHECK (pick IS NULL OR (pick >= 1 AND pick <= cardinality(options))),
    state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'answered', 'declined', 'withdrawn')),
    answer_option SMALLINT,
    answer TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at TIMESTAMPTZ
);
