package adapt

import "testing"

// TestDataModelCalendar：Application.spec.calendar 进入数据模型（工作日函数的默认日历，ADR-090）。
func TestDataModelCalendar(t *testing.T) {
	app := fixtureApp(t, nil)
	app.Application.Spec.Calendar = "support"
	a, err := DataModel(app, fixtureModel(t, app), 1, "paas.example.com", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if a.Calendar != "support" {
		t.Fatalf("Calendar = %q", a.Calendar)
	}
}
