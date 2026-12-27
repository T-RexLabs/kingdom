package state

import (
	"testing"
	"time"

	"kingdom/internal/dbmigrations"
	"kingdom/internal/testutil/testdb"
)

func TestRexyConsultationScopeMigration(t *testing.T) {
	db := testdb.Empty(t)
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	names, err := dbmigrations.List()
	if err != nil {
		t.Fatal(err)
	}
	const scopeMigration = "0021_rexy_bundled_consultations.up.sql"
	var beforeExpansion []dbmigrations.Migration
	for _, name := range names {
		if name >= scopeMigration {
			break
		}
		raw, err := dbmigrations.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		beforeExpansion = append(beforeExpansion, dbmigrations.Migration{Name: name, SQL: raw})
	}
	if err := dbmigrations.Apply(t.Context(), db, beforeExpansion, now); err != nil {
		t.Fatal(err)
	}
	seedMinimumGraph(t, db)
	mustExec(t, db, `INSERT INTO workflow_runs
		(run_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, rexy_advisor_model)
		SELECT 'architecture_run', work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, 'original-model'
		FROM workflow_runs WHERE run_id = 'run_1'`)
	scopeSQL, err := dbmigrations.Read(scopeMigration)
	if err != nil {
		t.Fatal(err)
	}
	throughExpansion := append(beforeExpansion, dbmigrations.Migration{Name: scopeMigration, SQL: scopeSQL})
	if err := dbmigrations.Apply(t.Context(), db, throughExpansion, now); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO workflow_runs
		(run_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, rexy_advisor_model, rexy_all_bundled_consultations)
		SELECT 'expanded_run', work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at, 'expanded-model', 1
		FROM workflow_runs WHERE run_id = 'run_1'`)
	if err := dbmigrations.ApplyAll(t.Context(), db, now); err != nil {
		t.Fatal(err)
	}

	for _, scenario := range []struct {
		runID, wantModel string
		wantAll          bool
	}{
		{runID: "run_1"},
		{runID: "architecture_run", wantModel: "original-model"},
		{runID: "expanded_run", wantModel: "expanded-model", wantAll: true},
	} {
		t.Run(scenario.runID, func(t *testing.T) {
			var backend, model string
			var all bool
			err := db.QueryRow(`SELECT backend_engine, rexy_advisor_model, rexy_all_bundled_consultations
				FROM workflow_runs WHERE run_id = ?`, scenario.runID).Scan(&backend, &model, &all)
			if err != nil || backend != "opencode" || model != scenario.wantModel || all != scenario.wantAll {
				t.Fatalf("backend=%q model=%q want %q expanded=%t want %t err=%v", backend, model, scenario.wantModel, all, scenario.wantAll, err)
			}
		})
	}
}
