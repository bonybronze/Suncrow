package db

import (
	"fmt"
	"testing"
	"time"
)

func TestCountTaskPriorityTargetsUsesApprovedScopeAndCap(t *testing.T) {
	d := priorityTestDB(t)
	marker := fmt.Sprintf("priority-scope-targets-%d", time.Now().UnixNano())
	root := marker + ".example.test"

	createScopedTask := func(approved bool) int64 {
		t.Helper()
		task, err := d.CreateTask("priority target count", "goal", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cleanupErr(t, "task", d.DeleteTask(task.ID)) })
		if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,domain,source,approved_by_operator,approved_by,approved_at)
VALUES($1,'root_domain',$2,'manual',$3,'tester',now())`, task.ID, root, approved); err != nil {
			t.Fatal(err)
		}
		return task.ID
	}

	insertAsset := func(host, rootDomain string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain) VALUES('subdomain',$1,$2) RETURNING id`,
			host, rootDomain).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id) })
		return id
	}

	// An asset outside the approved root must not influence the count.
	insertAsset("outside."+marker+".example.test", "other-"+root)

	taskID := createScopedTask(true)
	store := d.Assets()
	for i := 0; i < 4; i++ {
		insertAsset(fmt.Sprintf("h%d.%s", i, root), root)
	}
	got, err := store.CountTaskPriorityTargets(taskID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != 4 {
		t.Fatalf("targets = %d, want 4", got)
	}

	insertAsset("h4."+root, root)
	got, err = store.CountTaskPriorityTargets(taskID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != 5 {
		t.Fatalf("targets at threshold = %d, want 5", got)
	}

	insertAsset("h5."+root, root)
	got, err = store.CountTaskPriorityTargets(taskID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != 5 {
		t.Fatalf("capped targets = %d, want 5", got)
	}
	got, err = store.CountTaskPriorityTargets(taskID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != 6 {
		t.Fatalf("uncapped targets = %d, want 6", got)
	}

	// Agent-proposed scope rows are coverage-only and must not count.
	unapprovedTaskID := createScopedTask(false)
	got, err = store.CountTaskPriorityTargets(unapprovedTaskID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != 0 {
		t.Fatalf("unapproved scope targets = %d, want 0", got)
	}
}
