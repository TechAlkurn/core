package activerecord

import (
	"slices"
	"testing"

	coredb "github.com/TechAlkurn/core/db"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type dataQueryModel struct {
	Id     uint32  `json:"id" gorm:"primaryKey"`
	Title  string  `json:"title"`
	Note   *string `json:"note"`
	Status uint32  `json:"status"`
}

type fakeQuery map[string]string

func (q fakeQuery) Query(key string) string { return q[key] }

func TestDataQueryEscapesLike(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	coredb.SetConnection(db)
	SetIsDebug(false)

	var rows []dataQueryModel
	stmt := NewAR[dataQueryModel]().DataQuery(fakeQuery{
		"title":  `50%_off\`,
		"note":   "a_b",
		"status": "2,3",
	}).Find(&rows)
	if stmt.Error != nil {
		t.Fatal(stmt.Error)
	}
	vars := stmt.Statement.Vars
	for _, want := range []any{`%50\%\_off\\%`, `%a\_b%`} {
		if !slices.Contains(vars, want) {
			t.Errorf("LIKE arg %q missing from %#v", want, vars)
		}
	}
	if slices.Contains(vars, any("%a_b%")) {
		t.Errorf("unescaped LIKE arg in %#v", vars)
	}
}
