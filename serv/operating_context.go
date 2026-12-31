package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/whereop"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
	"golang.org/x/text/currency"
	"golang.org/x/text/language"
)

const routeOperating = "/api/v1/agent/context"
const setupOperating = "/api/v1/setup/context"

type operatingField struct {
	Key      string            `json:"key"`
	Label    string            `json:"label"`
	Default  string            `json:"default"`
	Personal bool              `json:"personal"`
	Options  []string          `json:"options,omitempty"`
	Validate func(string) bool `json:"-"`
}

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
var months = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}

func validCurrency(v string) bool {
	u, e := currency.ParseISO(v)
	return e == nil && u.String() == v && v != "XXX" && v != "XTS"
}
func validZone(v string) bool {
	_, err := time.LoadLocation(v)
	return err == nil && v != "" && v != "Local"
}
func validList(v string, max int, valid func(string) bool) bool {
	parts := strings.Split(v, ",")
	if len(parts) > max {
		return false
	}
	seen := map[string]bool{}
	for _, p := range parts {
		if seen[p] || !valid(p) {
			return false
		}
		seen[p] = true
	}
	return true
}

// The registry drives both validation and the console. Only fields marked
// Personal can be overridden for display or scheduling by a member.
var operatingFields = []operatingField{
	{"zone", "Time zone", "UTC", true, nil, validZone},
	{"locale", "Language and locale", "en-US", true, nil, func(v string) bool { _, e := language.Parse(v); return len(v) <= 40 && e == nil }},
	{"units", "Display units", "source", true, []string{"source", "metric", "US customary", "imperial"}, nil},
	{"currency_target", "Reporting currency", "", false, nil, validCurrency},
	{"week_start", "First day of week", "Monday", false, weekdays, nil},
	{"fiscal_start", "First fiscal month", "January", false, months, nil},
	{"workdays", "Working days", "Monday,Tuesday,Wednesday,Thursday,Friday", false, nil, func(v string) bool {
		return validList(v, 7, func(s string) bool { return slices.Contains(weekdays, s) })
	}},
	{"holidays", "Holidays", "", false, nil, func(v string) bool {
		return validList(v, 366, func(s string) bool { _, e := time.Parse(time.DateOnly, s); return e == nil })
	}},
}

type measureBinding struct {
	Database       string `json:"database"`
	Schema         string `json:"schema"`
	Table          string `json:"table"`
	Column         string `json:"column"`
	Unit           string `json:"unit"`
	Scale          int    `json:"scale"`
	Currency       string `json:"currency,omitempty"`
	CurrencyColumn string `json:"currency_column,omitempty"`
}
type operatingSettings struct {
	Events   []gjagent.CalendarEvent                `json:"events,omitempty"`
	Sections map[string][]gjagent.OrganizationEntry `json:"sections,omitempty"`
	Values   map[string]string                      `json:"values"`
	Measures []measureBinding                       `json:"measures,omitempty"`
}
type operatingLayer struct {
	label    *gjagent.OperatingLabel
	labelKey string
	Revision int64 `json:"revision"`
	operatingSettings
}
type operatingLayers map[string]operatingLayer

// Replace all overrides for one editable scope at the current revision.
type operatingEdit struct {
	AccessRevision string `json:"access_revision,omitempty"`
	Scope          string `json:"scope" jsonschema:"enum=personal,enum=account,enum=label,enum=label_profile,enum=organization,enum=installation"`
	operatingLayer
}

type operatingView struct {
	AccessLabel        *gjagent.OperatingLabel  `json:"access_label,omitempty"`
	Labels             []gjagent.OperatingLabel `json:"labels,omitempty"`
	AccessRevision     string                   `json:"access_revision,omitempty"`
	OrganizationFields []organizationField      `json:"organization_fields,omitempty"`
	AccountName        string                   `json:"account_name,omitempty"`
	AccountDescription string                   `json:"account_description,omitempty"`
	Fields             []operatingField         `json:"fields"`
	Editable           []string                 `json:"editable"`
	Layers             operatingLayers          `json:"layers"`
	Effective          map[string]any           `json:"effective"`
	Origins            map[string]string        `json:"origins"`
}

var operatingCols = storecols.OperatingContext
var operatingRows = gql.Rows(operatingCols).Where(gql.Match(operatingCols.Scope, "eq", gql.Param("v1")))
var latestOperating = mustStoreRows(operatingRows.OrderBy(operatingCols.Revision.Desc()).Limit(1).Select(operatingCols.Revision, operatingCols.Document))
var pinnedOperating = mustStoreRows(operatingRows.Where(gql.Match(operatingCols.Revision, "eq", gql.Param("v2"))).Select(operatingCols.Revision, operatingCols.Document))
var insertOperating = mustStoreRows(insertColumns(operatingCols.Table, operatingCols.Scope, operatingCols.Revision, operatingCols.Document, operatingCols.Actor))

func operatingScope(ctx context.Context, scope string) string {
	switch scope {
	case "installation":
		return scope
	case "account", "organization":
		return scope + ":" + hashString(workAccountID(ctx))
	case "label", "label_profile":
		if t, ok := ctx.Value(labelTargetKey{}).(labelTarget); ok && t.key != "" {
			return scope + ":" + t.key
		}
	case "personal":
		if _, ok := artifactUserID(ctx); ok {
			return "member:" + capabilityMemberKey(ctx)
		}
	}
	return ""
}

func (s *graphjinService) operatingLayer(ctx context.Context, scope string, revision int64) (operatingLayer, error) {
	layer := operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{}}}
	db, kind, _, ok := s.artifactDB()
	key := operatingScope(ctx, scope)
	// A demo can supply the initial installation layer. An explicit
	// settings revision replaces the entire list, including a cleared list.
	if a, demo := s.fs.(*runtimeAssets); demo && scope == "installation" && revision <= 0 {
		layer.Measures = slices.Clone(a.measures)
	}
	if !ok || key == "" || revision == 0 {
		return layer, nil
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	doc := latestOperating
	args := []any{key}
	if revision > 0 {
		doc = pinnedOperating
		args = append(args, revision)
	}
	var raw string
	err := storeStatement(kind, schema, doc).Row(ctx, accessConnection(ctx, db), args...).Scan(&layer.Revision, &raw)
	if errors.Is(err, sql.ErrNoRows) && revision < 0 {
		return layer, nil
	}
	if err != nil {
		return layer, fmt.Errorf("read operating context: %w", err)
	}
	layer.Measures = nil
	err = json.Unmarshal([]byte(raw), &layer.operatingSettings)
	return layer, err
}

func (s *graphjinService) operatingLayers(ctx context.Context) (operatingLayers, error) {
	layers := operatingLayers{}
	for _, scope := range []string{"installation", "account", "personal"} {
		layer, e := s.operatingLayer(ctx, scope, -1)
		if e != nil {
			return nil, e
		}
		layers[scope] = layer
	}
	organization, err := s.organizationLayer(ctx)
	if err != nil {
		return nil, err
	}
	if organization.Values != nil {
		layers["organization"] = organization
	}
	return layers, s.memberLabelLayers(ctx, layers)
}

func (layers operatingLayers) resolve(now time.Time) *gjagent.OperatingContext {
	c := gjagent.DefaultOperatingContext(now)
	c.Origins = map[string]string{}
	c.Personal = map[string]string{}
	c.Revisions = map[string]int64{}
	for k, l := range layers {
		c.Revisions[k] = l.Revision
	}
	for _, scope := range []string{"installation", "account", "label", "personal"} {
		for _, event := range layers[scope].Events {
			event.Scope = scope
			c.Events = append(c.Events, event)
		}
	}
	c.Organization = organizationForLabel(layers["organization"], layers["label_profile"])
	for _, scope := range []string{"organization", "label_profile"} {
		for field := range layers[scope].Values {
			c.Origins["organization."+field] = scope
		}
	}
	c.Label, c.LabelKey = layers["label"].label, layers["label"].labelKey
	settings := map[string]string{}
	for _, f := range operatingFields {
		v, source := f.Default, "default"
		for _, scope := range []string{"installation", "account", "label"} {
			if val := layers[scope].Values[f.Key]; val != "" {
				v, source = val, scope
			}
		}
		settings[f.Key] = v
		c.Origins[f.Key] = source
		if f.Personal {
			if val := layers["personal"].Values[f.Key]; val != "" {
				v, source = val, "personal"
			}
			c.Personal[f.Key] = v
			c.Origins["personal."+f.Key] = source
		}
	}
	r := &c.Reporting
	r.Zone, r.Locale, r.Units, r.Currency = settings["zone"], settings["locale"], settings["units"], settings["currency_target"]
	r.WeekStart = time.Weekday(slices.Index(weekdays, settings["week_start"]))
	r.FiscalStart = time.Month(1 + slices.Index(months, settings["fiscal_start"]))
	r.Workdays = strings.Split(settings["workdays"], ",")
	if h := settings["holidays"]; h != "" {
		r.Holidays = strings.Split(h, ",")
	}
	return c
}

func (s *graphjinService) operatingNow() time.Time {
	if s.agentNow != nil {
		return s.agentNow()
	}
	return time.Now()
}

func (s *graphjinService) ensureOperating(ctx context.Context, req *gjagent.Request) error {
	if req.Operating != nil {
		if req.Operating.LabelKey != "" || workspaceScope(ctx).label != "" {
			target, err := activeLabel(ctx)
			if err != nil || target.key != req.Operating.LabelKey {
				return errChatAccess
			}
		}
		return nil
	}
	layers, err := s.operatingLayers(ctx)
	if err != nil {
		return err
	}
	req.Operating = layers.resolve(s.operatingNow())
	if s.canReadCommunity(ctx) {
		rev, e := s.definitionRevision(ctx, req.Operating.LabelKey)
		if e != nil {
			return e
		}
		req.Operating.Revisions["definitions"] = rev
	}
	return nil
}

var measureUnit = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_/%.-]{0,31}$`)

func (s *graphjinService) validateOperating(ctx context.Context, scope string, d operatingSettings) error {
	if len(d.Events) > 48 {
		return errors.New("use up to 48 calendar entries per scope")
	}
	for _, e := range d.Events {
		if err := e.Validate(); err != nil {
			return err
		}
	}
	if scope == "label_profile" {
		return validateOrganization(d, true)
	}
	if scope == "organization" {
		return validateOrganization(d, s.workspaceDirectory != nil)
	}
	if d.Sections != nil {
		return errors.New("sections belong to the organization profile")
	}
	for k, v := range d.Values {
		i := slices.IndexFunc(operatingFields, func(f operatingField) bool { return f.Key == k })
		if i < 0 {
			return errors.New("unknown setting")
		}
		f := operatingFields[i]
		if v == "" || scope == "personal" && !f.Personal || f.Validate != nil && !f.Validate(v) || f.Options != nil && !slices.Contains(f.Options, v) {
			return fmt.Errorf("invalid %s", f.Label)
		}
	}
	if scope != "installation" && len(d.Measures) > 0 {
		return errors.New("only setup can declare measures")
	}
	if err := checkMeasureBindings(d.Measures); err != nil {
		return err
	}
	for _, m := range d.Measures {
		if !s.visibleMeasure(ctx, m) {
			return errors.New("check the source, schema, numeric measure and text currency column")
		}
	}
	return nil
}

func checkMeasureBindings(measures []measureBinding) error {
	if len(measures) > 128 {
		return errors.New("only setup can declare up to 128 measures")
	}
	seen := map[[4]string]bool{}
	for _, m := range measures {
		key := [4]string{m.Database, m.Schema, m.Table, m.Column}
		if seen[key] || !measureUnit.MatchString(m.Unit) || m.Scale < 0 || m.Scale > 9 || m.Currency != "" && (!validCurrency(m.Currency) || m.CurrencyColumn != "") || m.Database == "" || m.Table == "" || m.Column == "" {
			return errors.New("invalid or duplicate measure, currency or decimal scale")
		}
		seen[key] = true
	}
	return nil
}

func (s *graphjinService) visibleMeasure(ctx context.Context, m measureBinding) bool {
	schema, err := s.gj().GetTableSchemaFor(ctx, m.Database, m.Table)
	if err != nil || schema.Blocked || schema.Name != m.Table || schema.Schema != m.Schema {
		return false
	}
	amount, code := false, m.CurrencyColumn == ""
	for _, c := range schema.Columns {
		if c.Array {
			continue
		}
		if c.Name == m.Column && isNumericColumn(c) {
			amount = true
		}
		if c.Name == m.CurrencyColumn && whereop.Classify(c.Type, false) == whereop.Text {
			code = true
		}
	}
	rowCurrency := core.MoneyDimension(m.Column, func(name string) bool {
		return slices.ContainsFunc(schema.Columns, func(c core.ColumnInfo) bool { return c.Name == name })
	})
	return amount && code && (rowCurrency == "" || rowCurrency == m.CurrencyColumn)
}

var errOperatingConflict = errors.New("settings changed, reload and try again")

func (s *graphjinService) saveOperating(ctx context.Context, scope string, l operatingLayer) error {
	db, kind, _, ok := s.artifactDB()
	actor, _ := artifactUserID(ctx)
	key := operatingScope(ctx, scope)
	if !ok || key == "" || actor == "" || !core.SourceAccessStillCurrent(ctx) {
		return errChatAccess
	}
	current, err := s.operatingLayer(ctx, scope, -1)
	if err != nil {
		return err
	}
	if l.Revision != current.Revision {
		return errOperatingConflict
	}
	// Earlier clients omit events. An explicit empty list clears the layer.
	if l.Events == nil {
		l.Events = current.Events
	}
	raw, err := json.Marshal(l.operatingSettings)
	if err != nil {
		return err
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	_, err = storeAutocommit(ctx, db, kind, storeStatement(kind, schema, insertOperating), key, l.Revision+1, string(raw), actor)
	if err != nil {
		if after, e := s.operatingLayer(ctx, scope, -1); e == nil && after.Revision != l.Revision {
			return errOperatingConflict
		}
	}
	return err
}

func (s1 *HttpService) operatingHTTP(ah auth.HandlerFunc, setup bool) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		// Directory-free sessions carry verified role and account claims.
		// Already scoped memberships retain their bound identity.
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		_, user := artifactUserID(ctx)
		m, member := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		admin := s.installationAdmin(ctx)
		if !user || isAgentCaller(ctx) || !consoleSameOrigin(r) || !s.artifactStoreConfigured() || !core.SourceAccessStillCurrent(ctx) || setup && !admin || !setup && s.workspaceDirectory != nil && !member {
			workspaceError(w, 403, "context unavailable")
			return
		}
		editable := []string{"personal"}
		if admin || member && m.Role == "admin" {
			editable = append(editable, "account", "organization")
		}
		if setup {
			editable = []string{"installation"}
		}
		var target labelTarget
		if r.URL.Query().Has("label_id") {
			if setup || !member || s.workspaceDirectory == nil || !slices.Contains(editable, "account") {
				workspaceError(w, 403, "cannot select an access label")
				return
			}
			var err error
			target, err = s.workspaceDirectory.operatingLabel(ctx, m, r.URL.Query().Get("label_id"))
			if err != nil {
				workspaceError(w, 404, "label unavailable")
				return
			}
			ctx = context.WithValue(ctx, labelTargetKey{}, target)
			editable = []string{"label", "label_profile"}
		}
		if r.Method == http.MethodPatch {
			var edit operatingEdit
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&edit) != nil || dec.Decode(new(any)) != io.EOF || edit.Values == nil {
				workspaceError(w, 400, "provide scope, revision and values")
				return
			}
			if !slices.Contains(editable, edit.Scope) {
				workspaceError(w, 403, "cannot edit this scope")
				return
			}
			if labelScope(edit.Scope) && (edit.AccessRevision == "" || edit.AccessRevision != workspaceScope(ctx).version) {
				workspaceError(w, 409, "access changed, reload before editing")
				return
			}
			if err := s.validateOperating(ctx, edit.Scope, edit.operatingSettings); err != nil {
				workspaceError(w, 400, err.Error())
				return
			}
			if err := s.saveOperating(ctx, edit.Scope, edit.operatingLayer); err != nil {
				if errors.Is(err, errOperatingConflict) {
					workspaceError(w, 409, err.Error())
					return
				}
				workspaceError(w, 503, "settings could not be saved")
				return
			}
		} else if r.Method != http.MethodGet {
			workspaceError(w, 405, "use GET or PATCH")
			return
		}
		layers, err := s.operatingLayers(ctx)
		if err != nil {
			workspaceError(w, 503, "settings could not be loaded")
			return
		}
		view := operatingView{Fields: operatingFields, Editable: editable, Layers: layers}
		if setup {
			delete(layers, "label")
			delete(layers, "label_profile")
			delete(layers, "organization")
			delete(layers, "account")
			delete(layers, "personal")
		} else {
			view.OrganizationFields = organizationFields
			if target.key != "" {
				if err := s.labelLayers(ctx, layers, target); err != nil {
					workspaceError(w, 403, "label unavailable")
					return
				}
				delete(layers, "personal")
				view.AccessRevision = workspaceScope(ctx).version
			}
			if d := s.workspaceDirectory; d != nil && member {
				view.AccountName = layers["organization"].Values["name"]
				if slices.Contains(editable, "organization") {
					view.Labels, err = d.operatingLabels(ctx, m.ID)
					if err != nil {
						workspaceError(w, 503, "labels unavailable")
						return
					}
					if err := d.statement(wsAccountDescription).Row(ctx, d.db, m.ID).Scan(&view.AccountDescription); err != nil {
						workspaceError(w, 503, "account description could not be loaded")
						return
					}
				}
			}
			l := layers["installation"]
			l.Measures = nil
			layers["installation"] = l
		}
		c := layers.resolve(s.operatingNow())
		if !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, 403, "access changed")
			return
		}
		view.AccessLabel = c.Label
		if c.Label != nil {
			view.AccessRevision = workspaceScope(ctx).version
		}
		view.Effective, view.Origins = c.Prompt(), c.Origins
		writeJSONStatus(w, 200, view)
	}), ah)
}

type operatingKey struct{}

// Use trusted scheduler evidence, never a caller's event-shaped attachment.
func applyRoutineClock(req *gjagent.Request, event watchDeliveryEvent, once bool) {
	var e struct {
		Schedule struct {
			At   string `json:"scheduled_for"`
			Zone string `json:"timezone"`
		} `json:"schedule"`
	}
	if json.Unmarshal([]byte(event.EvidenceJSON), &e) != nil {
		return
	}
	due, err := time.Parse(time.RFC3339Nano, e.Schedule.At)
	if err != nil || !validZone(e.Schedule.Zone) {
		return
	}
	c := req.Operating
	c.AsOf = due.UTC()
	// One-time check-backs encode an instant as a UTC cron. They keep the
	// account calendar for business questions.
	if !once {
		c.Reporting.Zone = e.Schedule.Zone
		c.Origins["zone"] = "schedule"
	}
}

func (s *graphjinService) watchOperatingContext(ctx context.Context, scalar bool) (context.Context, error) {
	if ctx.Value(operatingKey{}) == nil {
		layers, err := s.operatingLayers(ctx)
		if err != nil {
			return ctx, err
		}
		ctx = context.WithValue(ctx, operatingKey{}, layers.resolve(s.operatingNow()).Worker())
	}
	return s.measureContext(ctx, scalar)
}
