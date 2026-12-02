package status

import (
	"strings"
	"testing"
	"time"
)

func TestSTAT02_FormatBODStrictlyMatchesTemplate(t *testing.T) {
	date := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	tasks := []Task{
		{
			ID:              "T1",
			Description:     "Updating Excel for Industrial MSL",
			ExpectedOutcome: "Industrial MSL Excel updated",
			Status:          StatusIP,
			Priority:        PriorityM,
		},
		{
			ID:              "T2",
			Description:     "Testing Qubefini Scheduler",
			ExpectedOutcome: "Scheduler verified",
			Status:          StatusNS,
			Priority:        PriorityH,
		},
	}

	out, err := FormatBOD(date, tasks, "", "", "", "")
	if err != nil {
		t.Fatalf("FormatBOD failed: %v", err)
	}

	for _, want := range []string{
		"BOD | Date: 25-Nov-2026",
		"Planned Work:\n[T1] – Updating Excel for Industrial MSL – Industrial MSL Excel updated – IP – M",
		"CF (Carry Forward):\n[T2] – Testing Qubefini Scheduler – Scheduler verified – NS – H",
		"NA (New/Additional Work):\nNone",
		"BLK (Blockers):\nNone",
		"Availability:\nNone",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\ngot:\n%s", want, out)
		}
	}
	if strings.Contains(out, "**") {
		t.Errorf("output must not contain markdown bolding:\n%s", out)
	}
}

func TestSTAT03_OnlyOneTaskInIP(t *testing.T) {
	raw := "- Task one (IP)\n- Task two (IP)"
	tasks, err := ParsePointers(raw, nil, StatusNS, false)
	if err != nil {
		t.Fatalf("ParsePointers failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("got %d tasks, want 2", len(tasks))
	}
	if tasks[0].Status != StatusDEF {
		t.Errorf("first task status = %s, want DEF", tasks[0].Status)
	}
	if tasks[1].Status != StatusIP {
		t.Errorf("second task status = %s, want IP", tasks[1].Status)
	}
}

func TestSTAT02_ParsePointersSplitsDescriptionAndOutcome(t *testing.T) {
	raw := "Updating the Excel working for Industrial MSL Working – Industrial MSL Excel working updated\n" +
		"Testing the Qubefini Scheduler and UI with Tanuv (Pull Process Scheduler tested) – Verify and update Qubefini features list for schedule updates and function improvements"
	tasks, err := ParsePointers(raw, nil, StatusNS, false)
	if err != nil {
		t.Fatalf("ParsePointers failed: %v", err)
	}
	if tasks[0].Description != "Updating the Excel working for Industrial MSL Working" {
		t.Fatalf("unexpected desc: %q", tasks[0].Description)
	}
	if tasks[0].ExpectedOutcome != "Industrial MSL Excel working updated" {
		t.Fatalf("unexpected outcome: %q", tasks[0].ExpectedOutcome)
	}
}

func TestSTAT14_ParsePointersSupportsPrefixIP(t *testing.T) {
	raw := "First task\nIP - Second task\n(NS) Third task"
	tasks, err := ParsePointers(raw, nil, StatusNS, false)
	if err != nil {
		t.Fatalf("ParsePointers failed: %v", err)
	}
	if len(tasks) != 3 {
		t.Fatalf("got %d tasks, want 3", len(tasks))
	}
	if tasks[0].Status != StatusNS {
		t.Errorf("task 0 status = %s, want NS", tasks[0].Status)
	}
	if tasks[1].Status != StatusIP || tasks[1].Description != "Second task" {
		t.Errorf("task 1 = %+v, want IP + 'Second task'", tasks[1])
	}
	if tasks[2].Status != StatusNS || tasks[2].Description != "Third task" {
		t.Errorf("task 2 = %+v, want NS + 'Third task'", tasks[2])
	}
}

func TestSTAT15_ReorderBODWithIPFirst(t *testing.T) {
	raw := "updated the industrial msl logic in tm1\n" +
		"create the Tm1 technical design flow diagram and document -IP\n" +
		"[T1] – Updating the Excel working for Industrial MSL Working\n" +
		"[T2] – Testing the Qubefini Scheduler and UI with Tanuv (Pull Process Scheduler tested)"
	tasks, err := ParsePointers(raw, nil, StatusNS, false)
	if err != nil {
		t.Fatalf("ParsePointers failed: %v", err)
	}
	ordered := ReorderBODWithIPFirst(tasks)
	if len(ordered) != 4 {
		t.Fatalf("got %d tasks, want 4", len(ordered))
	}
	if ordered[0].ID != "T1" || ordered[0].Status != StatusIP || ordered[0].Description != "Create the TM1 technical design flow diagram and document" {
		t.Fatalf("T1 mismatch: %+v", ordered[0])
	}
	if ordered[1].ID != "T2" || ordered[2].ID != "T3" || ordered[3].ID != "T4" {
		t.Fatalf("sequential IDs mismatch: %+v", ordered)
	}
}

func TestPORT03_PORT04_GrammarRephraseAndDefaultPriority(t *testing.T) {
	tasks, err := ParsePointersWithOptions("updated the tm1 logic", nil, ParseOptions{
		DefaultStatus:   StatusIP,
		DefaultPriority: PriorityH,
		GrammarCheck:    false,
		RephraseCheck:   false,
	})
	if err != nil {
		t.Fatalf("ParsePointersWithOptions failed: %v", err)
	}
	if tasks[0].Priority != PriorityH {
		t.Fatalf("got priority %s, want H", tasks[0].Priority)
	}
	if tasks[0].Description != "updated the tm1 logic" {
		t.Fatalf("expected raw description when checks disabled, got %q", tasks[0].Description)
	}
}
