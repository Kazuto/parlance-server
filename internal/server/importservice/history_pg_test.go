package importservice

import (
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/kazuto/parlance-server/gen/parlance/v1"
	"github.com/kazuto/parlance-server/internal/middleware"
	"github.com/kazuto/parlance-server/internal/models"
)

// historyRow is a history row as the tests compare it
type historyRow struct {
	Key, Action, Translation, Status, UserID string
}

// importHistory runs the import and returns the history rows it wrote, by key and action
func (f *outdatedFixture) importHistory(t *testing.T, req *pb.ImportJsonRequest) []historyRow {
	t.Helper()

	start := time.Now()

	if _, err := f.server.ImportJson(f.ctx, connect.NewRequest(req)); err != nil {
		t.Fatalf("ImportJson(%v) error = %v", req, err)
	}

	var rows []historyRow
	if err := f.db.Raw(`
		SELECT e.key, h.action, h.translation, h.status, COALESCE(h.user_id::text, '') AS user_id
		FROM localization_history h JOIN entries e ON e.id = h.entry_id
		WHERE h.changed_at > ?
		ORDER BY e.key, h.action`, start).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}

	return rows
}

// The import saves its rows without hooks, so it writes their history itself, as the
// hooks would. Unchanged translations it doesn't approve are left as they are.
func TestImportHistory(t *testing.T) {
	f := setupOutdatedFixture(t)
	user := middleware.UserID(f.ctx)
	scopes := []string{f.scope.ID}

	loadEntries := func() map[string]models.Entry {
		var entries []models.Entry
		if err := f.db.Find(&entries).Error; err != nil {
			t.Fatal(err)
		}

		byKey := map[string]models.Entry{}
		for _, entry := range entries {
			byKey[entry.Key] = entry
		}

		return byKey
	}

	var changedBefore, unchangedBefore models.Localization
	if err := f.db.First(&changedBefore, "entry_id = ? AND locale_id = ?", f.entries["a"].ID, f.german.ID).Error; err != nil {
		t.Fatal(err)
	}

	if err := f.db.First(&unchangedBefore, "entry_id = ? AND locale_id = ?", f.entries["b"].ID, f.german.ID).Error; err != nil {
		t.Fatal(err)
	}

	entriesBefore := loadEntries()

	got := f.importHistory(t, &pb.ImportJsonRequest{
		LocaleId: f.german.ID, ScopeIds: scopes,
		FileContent: []byte(`{"a":"A-neu","b":"B-de","new":"Neu"}`),
	})
	want := []historyRow{
		{"a", "updated", "A-neu", models.StatusDraft, user},
		{"new", "created", "Neu", models.StatusDraft, user},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("history of a changed, an unchanged and a new text = %v, want %v", got, want)
	}

	var changed, unchanged models.Localization
	if err := f.db.First(&changed, "id = ?", changedBefore.ID).Error; err != nil {
		t.Fatal(err)
	}

	if err := f.db.First(&unchanged, "id = ?", unchangedBefore.ID).Error; err != nil {
		t.Fatal(err)
	}

	if !changed.UpdatedAt.After(changedBefore.UpdatedAt) || changed.UpdatedBy == nil || *changed.UpdatedBy != user {
		t.Errorf("changed text written at %v by %v, want now by %s", changed.UpdatedAt, changed.UpdatedBy, user)
	}

	if !changed.CreatedAt.Equal(changedBefore.CreatedAt) || changed.Translation != "A-neu" || changed.Status != models.StatusDraft {
		t.Errorf("changed text = %q, %s, created at %v; want A-neu, draft, created at %v",
			changed.Translation, changed.Status, changed.CreatedAt, changedBefore.CreatedAt)
	}

	if !unchanged.UpdatedAt.Equal(unchangedBefore.UpdatedAt) || unchanged.UpdatedBy != nil {
		t.Errorf("unchanged text written at %v by %v, want it left as it was", unchanged.UpdatedAt, unchanged.UpdatedBy)
	}

	// Adding entries to the scope isn't an edit of the entries
	entriesAfter := loadEntries()
	for _, key := range []string{"a", "b"} {
		if !entriesAfter[key].UpdatedAt.Equal(entriesBefore[key].UpdatedAt) {
			t.Errorf("entry %s updated at %v, want %v", key, entriesAfter[key].UpdatedAt, entriesBefore[key].UpdatedAt)
		}
	}

	var link models.EntryScope
	if err := f.db.First(&link, "entry_id = ? AND scope_id = ?", entriesAfter["new"].ID, f.scope.ID).Error; err != nil {
		t.Fatalf("new entry not in the scope: %v", err)
	}

	if link.CreatedBy == nil || *link.CreatedBy != user {
		t.Errorf("new entry added to the scope by %v, want %s", link.CreatedBy, user)
	}

	// Approving writes the unchanged text too
	got = f.importHistory(t, &pb.ImportJsonRequest{
		LocaleId: f.german.ID, ScopeIds: scopes, Approve: true,
		FileContent: []byte(`{"b":"B-de"}`),
	})
	want = []historyRow{{"b", "updated", "B-de", models.StatusApproved, user}}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("history of an approved unchanged text = %v, want %v", got, want)
	}

	// REPLACE_ALL deletes the scope's texts, then creates the file's again
	got = f.importHistory(t, &pb.ImportJsonRequest{
		LocaleId: f.german.ID, ScopeIds: scopes, Mode: pb.ImportMode_IMPORT_MODE_REPLACE_ALL,
		FileContent: []byte(`{"a":"A-neu"}`),
	})
	want = []historyRow{
		{"a", "created", "A-neu", models.StatusDraft, user},
		{"a", "deleted", "A-neu", models.StatusDraft, user},
		{"b", "deleted", "B-de", models.StatusApproved, user},
		{"c", "deleted", "C-de", models.StatusApproved, user},
		{"new", "deleted", "Neu", models.StatusDraft, user},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("history of a replace-all = %v, want %v", got, want)
	}

	var remaining int64

	f.db.Model(&models.Localization{}).Where("locale_id = ?", f.german.ID).Count(&remaining)

	if remaining != 1 {
		t.Errorf("%d German texts after the replace-all, want 1", remaining)
	}
}
