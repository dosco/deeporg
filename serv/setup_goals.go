package serv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

const routeSetupGoals = "/api/v1/setup/goals"

// Conditions and assignments travel as JSON text so the browser never
// rounds database values outside JavaScript's integer range.
type setupGoalAction struct {
	GoalActionConfig
	Require string `json:"require"`
	Set     string `json:"set"`
}

func (s *graphjinService) setupGoals(w http.ResponseWriter, r *http.Request, ah auth.HandlerFunc) {
	ctx, ok := s.setupAdminContext(w, r, ah)
	if !ok {
		return
	}
	st := s.configStore()
	if st == nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "goal setup requires the installation store"})
		return
	}
	conf := s.conf()
	if r.Method == http.MethodGet {
		actions := make([]setupGoalAction, 0, len(conf.GoalPlanning.Actions))
		for _, a := range conf.GoalPlanning.Actions {
			require, _ := json.Marshal(a.Require)
			set, _ := json.Marshal(a.Set)
			actions = append(actions, setupGoalAction{a, string(require), string(set)})
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{"version": conf.storeVersion, "actions": actions,
			"state_machines": conf.GoalPlanning.StateMachines})
		return
	}
	if r.Method != http.MethodPatch {
		w.Header().Set("Allow", "GET, PATCH")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Version       string                   `json:"version"`
		Actions       []setupGoalAction        `json:"actions"`
		StateMachines []GoalStateMachineConfig `json:"state_machines"`
	}
	if !decodeSetupJSONLimit(w, r, &req, 256<<10) {
		return
	}
	badRequest := func(err error) {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
	}
	if req.Version == "" || req.Actions == nil || req.StateMachines == nil {
		badRequest(errors.New("provide the settings revision and both definition lists"))
		return
	}
	planning := GoalPlanningConfig{StateMachines: req.StateMachines}
	for _, a := range req.Actions {
		def := a.GoalActionConfig
		var err error
		if def.Require, err = decodeSetupGoalFields(a.Require); err == nil {
			def.Set, err = decodeSetupGoalFields(a.Set)
		}
		if err != nil {
			badRequest(fmt.Errorf("action %q: %w", a.Name, err))
			return
		}
		planning.Actions = append(planning.Actions, def)
	}

	lock := s.configLocker()
	lock.Lock()
	defer lock.Unlock()
	s.storeApplyMu.Lock()
	defer s.storeApplyMu.Unlock()
	version, err := s.configEditRevision(ctx, req.Version)
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not verify the settings revision")
		return
	}
	next := *s.conf()
	next.GoalPlanning = planning
	if _, err := next.goalPlanningOptions(); err != nil {
		badRequest(err)
		return
	}
	if err := validateSetupGoalTargets(s.gj(), planning); err != nil {
		badRequest(err)
		return
	}
	doc, err := readConfigForEdit(ctx, st, next.storeSealKey, version)
	if err == nil {
		doc, err = configWithGoalPlanning(doc, planning)
	}
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not update the settings document")
		return
	}
	ms := &mcpServer{service: s, ctx: ctx}
	stage, err := ms.prepareStagedService(&next, false)
	if err != nil || stage == nil || stage.gj == nil {
		if stage != nil {
			stage.close()
		}
		if err == nil {
			err = errors.New("connect a database before configuring goals")
		}
		badRequest(errors.New(redactRuntimeError(err)))
		return
	}
	version, err = writeStoredConfigIfVersion(ctx, st, next.storeSealKey, doc, version)
	if err != nil {
		stage.close()
		writeStoredConfigUpdateError(w, err, "could not save goal planning")
		return
	}
	next.SetStoreVersion(version)
	ms.commitStagedService(next, stage)
	s.storeSeenVersion = version
	s.invalidateCatalogCache()
	s.replyConfigChange(w, map[string]any{"version": version}, false)
}

func decodeSetupGoalFields(input string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewBufferString(input))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("conditions and assignments must be JSON objects")
	}
	return fields, checkGoalScalars(fields)
}

func configWithGoalPlanning(doc string, planning GoalPlanningConfig) (string, error) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(planning)
	if err != nil {
		return "", err
	}
	// Decode the JSON into YAML values so integers also stay numeric on disk.
	var value map[string]any
	if err := yaml.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	settings["goal_planning"] = value
	next, err := yaml.Marshal(settings)
	return string(next), err
}

func validateSetupGoalTargets(engine *core.GraphJin, planning GoalPlanningConfig) error {
	check := func(target GoalTableConfig, columns []string) error {
		schema, err := engine.GetTableSchemaForDatabaseSchema(target.Source, target.Schema, target.Table)
		if err != nil || schema.Blocked || schema.PrimaryKey == "" || len(schema.PrimaryKeys) > 1 ||
			schema.Type != "" && schema.Type != "table" {
			return fmt.Errorf("%s.%s needs a discoverable base table with one primary key", target.Source, target.Table)
		}
		for _, column := range columns {
			if !slices.ContainsFunc(schema.Columns, func(c core.ColumnInfo) bool { return c.Name == column && !c.Array }) {
				return fmt.Errorf("%s.%s does not have a scalar column named %s", target.Source, target.Table, column)
			}
		}
		return nil
	}
	for _, action := range planning.Actions {
		if err := check(action.GoalTableConfig, append(slices.Sorted(maps.Keys(action.Require)), slices.Sorted(maps.Keys(action.Set))...)); err != nil {
			return fmt.Errorf("action %q: %w", action.Name, err)
		}
	}
	for _, machine := range planning.StateMachines {
		if err := check(machine.GoalTableConfig, []string{machine.Column}); err != nil {
			return err
		}
	}
	return nil
}
