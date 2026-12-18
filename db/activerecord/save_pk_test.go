package activerecord

import (
	"strings"
	"testing"

	coredb "github.com/TechAlkurn/core/db"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type pkTestItem struct {
	Id     uint32 `gorm:"primaryKey;column:id" json:"id"`
	UserId uint32 `gorm:"column:user_id" json:"user_id"`
	Name   string `gorm:"column:name" json:"name"`
}

// The JSON tag of OwnerId differs from its DB column on purpose.
type pkTestPair struct {
	OwnerId uint32 `gorm:"primaryKey;autoIncrement:false;column:owner_id" json:"owner"`
	Lang    string `gorm:"primaryKey;column:lang" json:"lang"`
	Name    string `gorm:"column:name" json:"name"`
}

// dryRunDB never connects; it records every INSERT/UPDATE it would have run.
func dryRunDB(t *testing.T) (*gorm.DB, *[]string) {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	writes := &[]string{}
	record := func(tx *gorm.DB) {
		*writes = append(*writes, tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
	}
	if err := db.Callback().Update().After("gorm:update").Register("test:update", record); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Create().After("gorm:create").Register("test:create", record); err != nil {
		t.Fatal(err)
	}
	coredb.SetConnection(db)
	return db, writes
}

func onlyWrite(t *testing.T, writes []string) string {
	t.Helper()
	if len(writes) != 1 {
		t.Fatalf("want exactly one write, got %v", writes)
	}
	return writes[0]
}

// A body "id" must not redirect an update to another row.
func TestSaveDB_UpdateIgnoresBodyPrimaryKey(t *testing.T) {
	for _, bodyID := range []any{999, float64(999), "999", 0, nil} {
		db, writes := dryRunDB(t)
		item := &pkTestItem{Id: 5, UserId: 1, Name: "old"}
		fields := map[string]any{"id": bodyID, "name": "new"}
		if _, err := SaveDB(item, fields, db); err != nil {
			t.Fatalf("id=%v: %v", bodyID, err)
		}
		sql := onlyWrite(t, *writes)
		if !strings.Contains(sql, "`id` = 5") || strings.Contains(sql, "999") || !strings.Contains(sql, "'new'") {
			t.Errorf("id=%v: wrong update: %s", bodyID, sql)
		}
		if got, ok := fields["id"]; !ok || got != bodyID {
			t.Errorf("caller's map was modified: %v", fields)
		}
	}
}

func TestSaveDB_UpdateIgnoresCompositePrimaryKey(t *testing.T) {
	db, writes := dryRunDB(t)
	item := &pkTestPair{OwnerId: 5, Lang: "en", Name: "old"}
	if _, err := SaveDB(item, map[string]any{"owner": 999, "lang": "fr", "name": "new"}, db); err != nil {
		t.Fatal(err)
	}
	sql := onlyWrite(t, *writes)
	if !strings.Contains(sql, "`owner_id` = 5") || !strings.Contains(sql, "`lang` = 'en'") ||
		strings.Contains(sql, "999") || strings.Contains(sql, "'fr'") {
		t.Errorf("wrong update: %s", sql)
	}
}

// New records still take their key from the fields: language and mapping rows
// are created with an explicit composite key.
func TestSaveDB_InsertKeepsPrimaryKey(t *testing.T) {
	db, writes := dryRunDB(t)
	if _, err := SaveDB(&pkTestPair{}, map[string]any{"owner": 7, "lang": "fr", "name": "new"}, db); err != nil {
		t.Fatal(err)
	}
	sql := onlyWrite(t, *writes)
	if !strings.HasPrefix(sql, "INSERT") || !strings.Contains(sql, "7") || !strings.Contains(sql, "'fr'") {
		t.Errorf("wrong insert: %s", sql)
	}
}
