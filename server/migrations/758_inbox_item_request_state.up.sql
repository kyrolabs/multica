-- An inbox row that asks something of its recipient (a direct mention, an app
-- request, an issue assigned to them) is a request. request_state is 'open'
-- until the recipient answers it ('answered') or it ends without an answer
-- ('closed'); NULL for a row that only reports activity. No archive path
-- touches an open request. request_answer is the start of the reply that
-- answered it. Nullable with no default: a catalog-only change.
ALTER TABLE inbox_item ADD COLUMN IF NOT EXISTS request_state TEXT;
ALTER TABLE inbox_item ADD COLUMN IF NOT EXISTS request_answer TEXT;
ALTER TABLE inbox_item ADD COLUMN IF NOT EXISTS request_closed_at TIMESTAMPTZ;
