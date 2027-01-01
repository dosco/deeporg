package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	threadShareKind           = "thread_shares"
	sharePageSize             = 50
	maxSharePreviewBytes      = 4 << 20
	maxShareRequirementsBytes = 128 << 10
)

var (
	errShareCoverage  = errors.New("A reply has incomplete source or history information. This conversation must stay private.")
	errSharePrivate   = errors.New("This conversation includes private context or an unsupported operation. It cannot be shared.")
	errShareAccess    = errors.New("The required data access could not be verified for this conversation.")
	errShareRecipient = errors.New("Choose an active teammate in this account whose access can be verified.")
	errShareChanged   = errors.New("The conversation or recipient list changed. Review the share again.")
	errShareSize      = errors.New("This conversation is too large to share safely.")
)

// One private CAS row per thread, in the same store as routine audiences.
// Every recipient points at an immutable prefix. No transcript copies.
type threadShares struct {
	Account, Owner, Created string
	Recipients              []threadRecipient
	Editions                map[int64]sharedEdition
	History                 []threadShareEvent `json:"history,omitempty"`
}

type threadRecipient struct {
	Member  string         `json:"member"`
	Label   string         `json:"label"`
	Grant   string         `json:"grant"`
	Through int64          `json:"through"`
	Release *threadRelease `json:"release,omitempty"`
}

type sharedEdition struct {
	LabelKey     string `json:",omitempty"`
	Config       string
	Requirements []core.AuditFragment
	Digest       string
	// A one-page conversation already has its page fingerprint in Digest.
	Pages []string `json:",omitempty"`
}

type sharedMessage struct {
	Seq     int64  `json:"seq"`
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Historical dependencies must bind a specific source configuration. A
// directory-free embedding or an unversioned runtime cannot attest to that.
func (s *graphjinService) sharingEnabled() bool {
	return s.threadsEnabled() && s.workspaceDirectory != nil && s.accounts != nil && s.accounts.store != nil &&
		s.conf().storeVersion != "" && s.conf().storeVersion != storedConfigNoVersion
}

func (s *graphjinService) shareManagerAllowed(ctx context.Context) bool {
	return s.sharingEnabled() &&
		!isAgentCaller(ctx) && workAccountID(ctx) != "" && s.canReadThreadSource(ctx) &&
		s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionUpdate)
}

func (s *graphjinService) loadThreadShares(ctx context.Context, id string) (threadShares, string, error) {
	var a threadShares
	row, err := s.accounts.store.get(ctx, threadShareKind, id)
	if err != nil {
		return a, "", err
	}
	if row != nil && (json.Unmarshal(row.data, &a) != nil || a.Editions == nil || a.Account != workAccountID(ctx)) {
		return a, "", errThreadNotFound
	}
	if row == nil {
		a.Editions = make(map[int64]sharedEdition)
	}
	return a, routineAudienceVersion(row), nil
}

func (a *threadShares) matches(parent map[string]any) bool {
	return !isPrimaryHome(parent) && a.Owner != "" && a.Account != "" && a.Created != "" && matchesThreadOwner(parent, a.Owner, a.Account) &&
		stringMapValue(parent, "created_at") == a.Created && stringMapValue(parent, "channel") == "web" && stringMapValue(parent, "profile") == ""
}

func (s *graphjinService) activeThreadRecipients(ctx context.Context, a threadShares) ([]threadRecipient, error) {
	var active []threadRecipient
	for _, recipient := range a.Recipients {
		_, err := s.workspaceDirectory.grant(ctx, recipient.Member, a.Account)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		active = append(active, recipient)
	}
	return active, nil
}

func (s *graphjinService) saveThreadShares(ctx context.Context, id string, a threadShares, version string) error {
	for seq := range a.Editions {
		if !slices.ContainsFunc(a.Recipients, func(r threadRecipient) bool { return r.Through == seq }) {
			delete(a.Editions, seq)
		}
	}
	if len(jsonText(a.Editions)) > maxShareRequirementsBytes {
		return errShareSize
	}
	st := s.accounts.store
	var ok bool
	var err error
	if version == "new" {
		ok, err = st.insertIfAbsent(ctx, threadShareKind, id, a, time.Time{})
	} else {
		v, e := strconv.ParseInt(version, 10, 64)
		if e != nil {
			return errShareChanged
		}
		ok, err = st.updateIfVersion(ctx, threadShareKind, id, a, v, time.Time{})
	}
	if err != nil {
		return err
	}
	if !ok {
		return errShareChanged
	}
	return nil
}

// Keep only canonical bindings and the union of required columns. Presentation
// aliases, result counts and operation text never enter a share.
type shareTableKey struct{ source, schema, table, scope string }
type shareRequirements struct {
	labelKey  string
	fragments []core.AuditFragment
	sources   map[string]int
	tables    map[shareTableKey]int
	columns   map[shareTableKey]map[string]bool
	bytes     int
}

func (p *shareRequirements) add(f core.AuditFragment) error {
	if f.Kind != "database" || f.Mount != "" || f.Opaque || f.Failed != 0 || f.SchemaKey == "" || len(f.Uses) == 0 {
		return errSharePrivate
	}
	if p.sources == nil {
		p.sources = make(map[string]int)
		p.tables = make(map[shareTableKey]int)
		p.columns = make(map[shareTableKey]map[string]bool)
	}
	i, ok := p.sources[f.Source]
	if !ok {
		i = len(p.fragments)
		p.sources[f.Source] = i
		p.fragments = append(p.fragments, core.AuditFragment{Kind: f.Kind, Source: f.Source, SchemaKey: f.SchemaKey})
	}
	dest := &p.fragments[i]
	if dest.SchemaKey != f.SchemaKey {
		return errShareCoverage
	}
	for _, u := range f.Uses {
		if u.Mode != "read" || u.Scope == "" {
			return errSharePrivate
		}
		key := shareTableKey{f.Source, u.Schema, u.Table, u.Scope}
		j, ok := p.tables[key]
		if !ok {
			j = len(dest.Uses)
			p.tables[key] = j
			dest.Uses = append(dest.Uses, core.AuditTable{Table: u.Table, Schema: u.Schema, Mode: u.Mode, Scope: u.Scope})
			p.columns[key] = make(map[string]bool)
			p.bytes += len(u.Table) + len(u.Schema) + len(u.Scope) + 64
		}
		dst := &dest.Uses[j]
		dst.Functions = dst.Functions || u.Functions
		cols := p.columns[key]
		for _, c := range u.Columns {
			if !cols[c.Name] {
				cols[c.Name] = true
				dst.Columns = append(dst.Columns, core.AuditColumn{Name: c.Name})
				p.bytes += len(c.Name) + 16
			}
		}
		if p.bytes > maxShareRequirementsBytes {
			return errShareSize
		}
	}
	return nil
}

func (p *shareRequirements) fold(raw, config string, prior map[string]bool) error {
	var a threadAudit
	if raw == "" || json.Unmarshal([]byte(raw), &a) != nil || a.Version != 1 || a.Truncated || a.Coverage != "complete" || a.Queries == nil || a.Config != config || !a.Inputs.ReviewedInputs || a.Inputs.OtherHistory {
		return errShareCoverage
	}
	if key := a.Inputs.LabelKey; key != "" {
		if p.labelKey != "" && p.labelKey != key {
			return errSharePrivate
		}
		p.labelKey = key
	}
	if a.Inputs.Supplied {
		return errSharePrivate
	}
	for _, id := range a.Inputs.PriorRuns {
		if !prior[id] {
			return errShareCoverage
		}
	}
	for _, q := range a.Queries {
		if err := p.addQuery(q); err != nil {
			return err
		}
	}
	return nil
}

func (p *shareRequirements) addQuery(q threadQueryAudit) error {
	if q.Failed || q.Partial || q.DryRun || q.Operation != "query" || len(q.Fragments) == 0 {
		return errSharePrivate
	}
	for _, f := range q.Fragments {
		// The lead attests that its fixed artifact lookup returned no rows.
		// The system NanoDB now serves this lookup on store-backed installs.
		if q.EmptyLookup && len(q.Fragments) == 1 && (f.Kind == "managed" || f.Kind == "nanodb") &&
			len(f.Uses) == 1 && f.Uses[0].Table == "gj_artifacts" && f.Uses[0].Mode == "read" {
			continue
		}
		if f.Direct+f.Cached == 0 {
			return errShareCoverage
		}
		if err := p.add(f); err != nil {
			return err
		}
	}
	return nil
}

// A single statement pins both sides of the join. Re-read the exact plain
// text for creator review, fetching audit JSON only for new assistant turns.
func (s *graphjinService) sharePreview(ctx context.Context, id string, a threadShares, through int64) ([]sharedMessage, sharedEdition, error) {
	return s.scanShare(ctx, id, a, through, nil)
}

// Analysis needs the first occurrence of each dependency. An existing
// edition has already merged those occurrences, so only reuse it for
// ordinary publication where the caller has already selected a cutoff.
func (s *graphjinService) scanShare(ctx context.Context, id string, a threadShares, through int64, runs *[][]core.AuditFragment) ([]sharedMessage, sharedEdition, error) {
	var messages []sharedMessage
	var ed sharedEdition
	ed.Config = s.conf().storeVersion
	db, kind, ok := s.threadDB()
	if !ok || through < 2 || through%2 != 0 {
		return nil, ed, errShareCoverage
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	var base int64
	for seq, old := range a.Editions {
		if runs == nil && seq > base && seq <= through && old.Config == ed.Config {
			base = seq
		}
	}
	var p shareRequirements
	p.labelKey = a.Editions[base].LabelKey
	for _, f := range a.Editions[base].Requirements {
		if err := p.add(f); err != nil {
			return nil, ed, err
		}
	}
	rows, err := storeStatement(kind, schema, privateSharedMessages).Query(ctx, db, base, id, a.Account, a.Owner, through)
	if err != nil {
		return nil, ed, err
	}
	defer rows.Close()
	prior := map[string]bool{}
	var current string
	var size, auditBytes int
	for rows.Next() {
		var m sharedMessage
		var run, status string
		var outcome, audit sql.NullString
		if err = rows.Scan(&m.Seq, &m.Role, &m.Content, &run, &status, &outcome, &audit); err != nil {
			return nil, ed, err
		}
		size += len(m.Content) + 64
		if size > maxSharePreviewBytes {
			return nil, ed, errShareSize
		}
		if m.Seq != int64(len(messages))+1 || run == "" || prior[run] {
			return nil, ed, errShareCoverage
		}
		if m.Seq%2 == 1 {
			if m.Role != "user" {
				return nil, ed, errShareCoverage
			}
			current = run
		} else {
			if m.Role != "assistant" || current != run || status != gjagent.StatusAnswered && status != gjagent.StatusNeedsClarification {
				return nil, ed, errShareCoverage
			}
			if m.Seq > base {
				if outcome.String != runStatusDone {
					return nil, ed, errShareCoverage
				}
				if runs == nil {
					if err = p.fold(audit.String, ed.Config, prior); err != nil {
						return nil, ed, err
					}
				} else {
					// Analysis retains the dependencies of each turn, including repeats.
					auditBytes += len(audit.String)
					if auditBytes > 4*maxSharePreviewBytes {
						return nil, ed, errShareSize
					}
					runReq := shareRequirements{labelKey: p.labelKey}
					if err = runReq.fold(audit.String, ed.Config, prior); err != nil {
						return nil, ed, err
					}
					p.labelKey = runReq.labelKey
					ed.LabelKey = p.labelKey
					for _, fragment := range runReq.fragments {
						if err = p.add(fragment); err != nil {
							return nil, ed, err
						}
					}
					*runs = append(*runs, runReq.fragments)
				}
			}
			prior[run] = true
		}
		messages = append(messages, m)
	}
	if err = rows.Err(); err != nil {
		return nil, ed, err
	}
	if int64(len(messages)) != through {
		return nil, ed, errShareCoverage
	}
	if base > 0 && hashString(jsonText(messages[:base])) != a.Editions[base].Digest {
		return nil, ed, errShareChanged
	}
	ed.LabelKey = p.labelKey
	ed.Requirements = p.fragments
	ed.Digest = hashString(jsonText(messages))
	if old, ok := a.Editions[through]; ok && old.Digest != ed.Digest {
		// A new recipient must not change what another recipient sees.
		return nil, ed, errShareChanged
	}
	if len(messages) > sharePageSize {
		ed.Pages = sharePageDigests(messages)
	}
	return messages, ed, nil
}

func (s *graphjinService) sharedMessages(ctx context.Context, id string, a threadShares, after, through int64) ([]sharedMessage, error) {
	if _, _, ok := s.threadDB(); !ok {
		return nil, errThreadNotFound
	}
	query := s.storeQuery("messages", "seq role content").Where(
		gql.Eq("thread_id", id), gql.Eq("account_id", a.Account), gql.Eq("owner_id", a.Owner),
		gql.Gt("seq", after), gql.Lte("seq", through),
	).OrderBy(gql.Asc("seq")).Limit(sharePageSize)
	rows, err := s.internalStoreRows(ctx, query)
	if err != nil {
		return nil, err
	}
	if int64(len(rows)) != min(through-after, sharePageSize) {
		return nil, errThreadNotFound
	}
	var out []sharedMessage
	for _, row := range rows {
		seq := int64MapValue(row, "seq")
		if seq != after+int64(len(out))+1 {
			return nil, errThreadNotFound
		}
		out = append(out, sharedMessage{Seq: seq, Role: stringMapValue(row, "role"), Content: stringMapValue(row, "content")})
	}
	return out, nil
}

func sharePageDigests(messages []sharedMessage) []string {
	var pages []string
	for page := range slices.Chunk(messages, sharePageSize) {
		pages = append(pages, hashString(jsonText(page)))
	}
	return pages
}

// The sender's Copy button and the recipient's read use the same permission
// checks. Neither needs to load earlier runs or the rest of the transcript.
func (s *graphjinService) sharedView(owner, viewer context.Context, rec threadRecipient, ed sharedEdition) (through int64, pages []string, ok bool) {
	if !labelMatches(owner, ed.LabelKey) || !labelMatches(viewer, ed.LabelKey) || owner.Err() != nil || viewer.Err() != nil || rec.Through <= 0 || ed.Digest == "" || ed.Config != s.conf().storeVersion ||
		!s.shareManagerAllowed(owner) || !s.canReadThreadSource(viewer) {
		return 0, nil, false
	}
	if !s.collaborationSnapshot(owner, owner, false).allows(ed.Requirements) {
		return 0, nil, false
	}
	through, pages = rec.Through, ed.Pages
	required := ed.Requirements
	if release := rec.Release; release != nil {
		if !release.valid(s, viewer, owner, rec, ed) {
			return 0, nil, false
		}
		required, pages = release.Prefix, release.Pages
		if release.Mode == shareSummary {
			through = release.Readable
		}
	} else if through <= sharePageSize {
		pages = []string{ed.Digest}
	}
	return through, pages, int64(len(pages)) == (through+sharePageSize-1)/sharePageSize && s.collaborationSnapshot(owner, viewer, false).allows(required)
}

// Re-read the version after buffering. Every grant or boundary change is a CAS,
// so an old page can never continue a replacement share.
func (s *graphjinService) sharedPage(ctx context.Context, id, grant, version string, after int64) ([]byte, error) {
	a, rev, err := s.loadThreadShares(ctx, id)
	viewer, _ := artifactUserID(ctx)
	if err != nil || rev == "new" || after < 0 || (after != 0 || version != "") && version != rev {
		return nil, errThreadNotFound
	}
	i := slices.IndexFunc(a.Recipients, func(r threadRecipient) bool { return r.Member == viewer && r.Grant == grant })
	if i < 0 {
		return nil, errThreadNotFound
	}
	rec := a.Recipients[i]
	parent, err := s.threadStoreRow(ctx, id)
	if err != nil || !a.matches(parent) {
		return nil, errThreadNotFound
	}
	owner := s.ownerContext(ctx, a.Owner, accountRoleUser, a.Account)
	through, pages, ok := s.sharedView(owner, ctx, rec, a.Editions[rec.Through])
	if !ok || after%sharePageSize != 0 || (after > 0 && after >= through) {
		return nil, errThreadNotFound
	}
	page := []sharedMessage{}
	if through > 0 {
		page, err = s.sharedMessages(ctx, id, a, after, through)
		if err != nil || pages[after/sharePageSize] != hashString(jsonText(page)) {
			return nil, errThreadNotFound
		}
	}
	result := map[string]any{"version": rev, "through": through, "messages": page}
	if release := rec.Release; release != nil && release.Mode == shareSummary && after+int64(len(page)) == through {
		result["summary"] = release.Summary
	}
	body, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if !core.SourceAccessStillCurrent(owner) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errThreadNotFound
	}
	st := s.accounts.store
	var v int64
	if st.statement(configGetVersion).Row(ctx, st.db, threadShareKind, id).Scan(&v) != nil || strconv.FormatInt(v, 10) != rev {
		return nil, errThreadNotFound
	}
	s.recordWorkspaceUsage(ctx, "shared", "", core.SourceUse{Source: "Shared conversations", Cached: true})
	return body, nil
}
