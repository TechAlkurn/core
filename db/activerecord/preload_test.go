package activerecord

import (
	"reflect"
	"slices"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestPreload(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	stmt := Preload(db.Session(&gorm.Session{}), " ReviewByUser ", "", "ReviewToUser.Profile")
	got := make([]string, 0, len(stmt.Statement.Preloads))
	for name := range stmt.Statement.Preloads {
		got = append(got, name)
	}
	slices.Sort(got)
	if want := []string{"ReviewByUser", "ReviewToUser.Profile"}; !reflect.DeepEqual(got, want) {
		t.Errorf("preloads: got %v want %v", got, want)
	}
	if base := Preload(db.Session(&gorm.Session{})); len(base.Statement.Preloads) != 0 {
		t.Errorf("no names: got %v", base.Statement.Preloads)
	}
}
