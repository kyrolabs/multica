package migrations

import "testing"

// These names have already been recorded in deployed fork databases. Renaming
// the backfill would make the runner execute it again during an upstream merge.
func TestUpstreamMergePreservesDeployedInboxMigrationVersions(t *testing.T) {
	files := migrationFilesForLint(t, "*.up.sql")
	present := make(map[string]bool, len(files))
	for _, file := range files {
		present[ExtractVersion(file)] = true
	}
	for _, version := range []string{
		"758_inbox_item_request_state",
		"759_inbox_item_request_backfill",
		"kyro_001_issue_decision",
		"kyro_002_issue_decision_issue_idx",
		"kyro_003_inbox_request_close_rules",
	} {
		if !present[version] {
			t.Errorf("deployed inbox migration %q was removed or renamed; keep its ledger identity", version)
		}
	}
}
