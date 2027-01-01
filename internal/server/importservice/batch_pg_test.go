package importservice

import (
	"encoding/json"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/kazuto/parlance-server/gen/parlance/v1"
	"github.com/kazuto/parlance-server/internal/models"
)

// A file with more new translations than one statement can insert: Postgres takes at
// most 65,535 parameters, and a translation has 16.
func TestImportManyNewEntries(t *testing.T) {
	f := setupOutdatedFixture(t)

	const n = 5000

	texts := make(map[string]string, n)
	for i := range n {
		texts[fmt.Sprintf("many.key_%d", i)] = fmt.Sprintf("Text %d", i)
	}

	content, err := json.Marshal(texts)
	if err != nil {
		t.Fatal(err)
	}

	res, err := f.server.ImportJson(f.ctx, connect.NewRequest(&pb.ImportJsonRequest{
		LocaleId: f.german.ID, ScopeIds: []string{f.scope.ID}, FileContent: content,
	}))
	if err != nil {
		t.Fatalf("ImportJson() error = %v", err)
	}

	if got := res.Msg.Result.EntriesCreated; got != n {
		t.Errorf("EntriesCreated = %d, want %d", got, n)
	}

	var localizations, history, scoped int64

	imported := f.db.Model(&models.Entry{}).Select("id").Where("key LIKE 'many.%'")
	f.db.Model(&models.Localization{}).Where("locale_id = ? AND entry_id IN (?)", f.german.ID, imported).Count(&localizations)
	f.db.Model(&models.LocalizationHistory{}).Where("action = 'created' AND entry_id IN (?)", imported).Count(&history)
	f.db.Table("entry_scopes").Where("scope_id = ? AND entry_id IN (?)", f.scope.ID, imported).Count(&scoped)

	if localizations != n || history != n || scoped != n {
		t.Errorf("%d translations, %d history rows and %d scoped entries, want %d of each", localizations, history, scoped, n)
	}
}
