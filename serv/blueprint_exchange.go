package serv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const (
	exchangeKind   = "blueprint_exchange"
	exchangeFormat = "deeporg.exchange/v1"
	exchangeTerms  = "Use and adapt privately. Redistribute only the unchanged signed release with publisher attribution."
	exchangeTests  = "deeporg.report/v1: equality, above maximum, cutoff buckets"
)

var (
	errExchange      = errors.New("The Exchange release or review changed. Refresh the catalog and check it again.")
	errExchangeKey   = errors.New("Check the publisher name and public key through a separate trusted channel. The release must match both.")
	errExchangeFile  = errors.New("This release failed its signature, compatibility or example checks.")
	errExchangeAdmin = errors.New("An installation administrator must review this Exchange action.")
	errExchangeFull  = errors.New("This installation's curated Exchange is full. Existing releases are unchanged.")
)

// The only portable data is a signed wrapper around the canonical B2
// file. Even the terms and test runner are fixed, never publisher code.
type exchangeRelease struct {
	Format    string        `json:"format"`
	Publisher string        `json:"publisher"`
	Key       string        `json:"public_key"`
	Version   int           `json:"version"`
	Terms     string        `json:"terms"`
	Tests     string        `json:"tests"`
	Report    blueprintFile `json:"report"`
	Withdrawn bool          `json:"withdrawn"`
	Signature string        `json:"signature,omitempty"`
}

type blueprintOrigin struct {
	Publisher string `json:"publisher"`
	Key       string `json:"public_key"`
	Version   int    `json:"version"`
	Digest    string `json:"digest"`
	ID        string `json:"id"`
}

func (r exchangeRelease) origin() *blueprintOrigin {
	return &blueprintOrigin{r.Publisher, r.Key, r.Version, r.Report.Digest, documentHash(exchangeFormat, r.Key, r.Report.Blueprint.Name, r.Version, r.Report.Digest)}
}

func (r exchangeRelease) payload() []byte {
	r.Signature = ""
	b, _ := json.Marshal(r)
	return b
}

func (r exchangeRelease) text() string {
	b, _ := json.MarshalIndent(r, "", "  ")
	return string(b)
}

// Independently reconstruct every dependency and expected result before
// accepting even a correctly signed package. Require a canonical envelope.
func inspectExchangeFile(raw []byte) (exchangeRelease, error) {
	var r, empty exchangeRelease
	var compact bytes.Buffer
	if len(raw) > maxBlueprintBytes || json.Unmarshal(raw, &r) != nil || json.Compact(&compact, raw) != nil {
		return empty, errExchangeFile
	}
	encoded, _ := json.Marshal(r)
	if !bytes.Equal(compact.Bytes(), encoded) || r.Format != exchangeFormat || r.Terms != exchangeTerms || r.Tests != exchangeTests ||
		r.Version < 1 || r.Version > 1_000_000 || !blueprintID.MatchString(r.Publisher) || len(r.Publisher) > 48 {
		return empty, errExchangeFile
	}
	key, e := hex.DecodeString(r.Key)
	sig, se := hex.DecodeString(r.Signature)
	if e != nil || len(key) != ed25519.PublicKeySize || r.Key != hex.EncodeToString(key) || se != nil || r.Signature != hex.EncodeToString(sig) || !ed25519.Verify(key, r.payload(), sig) {
		return empty, errExchangeFile
	}
	if _, err := inspectBlueprintFile([]byte(r.Report.text())); err != nil {
		return empty, errExchangeFile
	}
	return r, nil
}

// One random signing identity per installation. Store only the encrypted
// seed. Creating a preview never releases a signature to the caller.
func (s *graphjinService) exchangeSigner(ctx context.Context) (ed25519.PrivateKey, error) {
	st := s.blueprintStore()
	if !s.installationAdmin(ctx) || st == nil || strings.TrimSpace(s.conf().storeSealKey) == "" {
		return nil, errExchangeAdmin
	}
	key := DeriveStoreSecret(s.conf().storeSealKey, "blueprint-publisher")
	row, err := st.get(ctx, exchangeKind, "signer")
	if err != nil {
		return nil, errExchange
	}
	if row == nil {
		_, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, errExchange
		}
		sealed, e := sealStoredConfig(key, hex.EncodeToString(priv.Seed()))
		if e != nil || !core.SourceAccessStillCurrent(ctx) {
			return nil, errExchange
		}
		if _, e = st.insertIfAbsent(ctx, exchangeKind, "signer", sealed, time.Time{}); e != nil {
			return nil, errExchange
		}
		row, err = st.get(ctx, exchangeKind, "signer")
	}
	var sealed string
	if err != nil || row == nil || json.Unmarshal(row.data, &sealed) != nil {
		return nil, errExchange
	}
	plain, e := openStoredConfig(key, sealed)
	seed, de := hex.DecodeString(plain)
	if e != nil || de != nil || len(seed) != ed25519.SeedSize {
		return nil, errExchange
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

type exchangeListing struct {
	Release   exchangeRelease `json:"release"`
	Owner     string          `json:"owner,omitempty"`
	Hidden    bool            `json:"hidden,omitempty"`
	Reports   []string        `json:"reports,omitempty"`
	At        time.Time       `json:"at"`
	Actor     string          `json:"actor"`
	RemovedAt *time.Time      `json:"removed_at,omitempty"`
	RemovedBy string          `json:"removed_by,omitempty"`
}

type exchangeCatalog struct {
	Items   []exchangeListing `json:"items"`
	version int64
}

func (s *graphjinService) loadExchange(ctx context.Context) (exchangeCatalog, error) {
	c := exchangeCatalog{version: -1}
	st := s.blueprintStore()
	if st == nil || !s.blueprintsAllowed(ctx) {
		return c, errExchange
	}
	row, err := st.get(ctx, exchangeKind, "catalog")
	if err != nil {
		return c, errExchange
	}
	if row != nil {
		if json.Unmarshal(row.data, &c) != nil || len(c.Items) > 24 {
			return c, errExchange
		}
		c.version = row.version
	}
	return c, nil
}

func (s *graphjinService) saveExchange(ctx context.Context, c exchangeCatalog) error {
	data, err := json.Marshal(c)
	if err != nil || len(data) > 60*1024 || len(c.Items) > 24 {
		return errExchangeFull
	}
	st := s.blueprintStore()
	if !s.blueprintsAllowed(ctx) || st == nil {
		return errExchange
	}
	var ok bool
	if c.version < 0 {
		ok, err = st.insertIfAbsent(ctx, exchangeKind, "catalog", c, time.Time{})
	} else {
		ok, err = st.updateIfVersion(ctx, exchangeKind, "catalog", c, c.version, time.Time{})
	}
	if err != nil || !ok {
		return errExchange
	}
	return nil
}

func (c exchangeCatalog) find(id string) *exchangeListing {
	for i := range c.Items {
		if c.Items[i].Release.origin().ID == id {
			return &c.Items[i]
		}
	}
	return nil
}

func (c exchangeCatalog) latest(name string) *exchangeListing {
	var head *exchangeListing
	for i := range c.Items {
		r := &c.Items[i]
		if r.Release.Report.Blueprint.Name == name && (head == nil || head.Release.Version < r.Release.Version) {
			head = r
		}
	}
	return head
}

func (c exchangeCatalog) available(id string) (exchangeRelease, error) {
	l := c.find(id)
	if l == nil || l.Hidden || l.Release.Withdrawn || c.latest(l.Release.Report.Blueprint.Name) != l {
		return exchangeRelease{}, errExchange
	}
	return inspectExchangeFile([]byte(l.Release.text()))
}

// Public listings contain no administrator, owner, report history or
// installation details. Removed releases remain visible to local owners
// as notices and to curators for audit, never as install candidates.
func (s *graphjinService) exchangeDirectory(ctx context.Context, ns string) (map[string]any, error) {
	c, err := s.loadExchange(ctx)
	if err != nil {
		return nil, err
	}
	lib, err := s.blueprintLibrary(ctx, ns)
	if err != nil {
		return nil, errExchange
	}
	admin := s.installationAdmin(ctx) && s.canManageBlueprint(ctx)
	var listings []map[string]any
	for i := range c.Items {
		l := &c.Items[i]
		r := l.Release
		o := r.origin()
		name := r.Report.Blueprint.Name
		d, _ := lib.find(name)
		active := c.latest(name) == l && !l.Hidden && !r.Withdrawn
		if _, e := inspectExchangeFile([]byte(r.text())); e != nil {
			return nil, errExchangeFile
		}
		if !admin && !active && !lib.references(o.ID) {
			continue
		}
		item := map[string]any{"origin": o, "name": name, "available": active, "withdrawn": r.Withdrawn, "hidden": l.Hidden, "maximum": r.Report.Maximum, "metric": r.Report.Blueprint.Metric.ID}
		if d.Origin != nil && d.Origin.Key == o.Key {
			item["installed"] = d.Origin.Version
		}
		if admin {
			item["reports"] = l.Reports
			item["listed_at"] = l.At
			item["removed_at"] = l.RemovedAt
			item["published_here"] = l.Owner == lib.key
		}
		listings = append(listings, item)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errExchange
	}
	return map[string]any{"items": listings, "admin": admin, "can_sign": admin && strings.TrimSpace(s.conf().storeSealKey) != "", "terms": exchangeTerms}, nil
}

func (lib blueprintLibrary) references(id string) bool {
	for _, d := range lib.Drafts {
		if d.Origin != nil && d.Origin.ID == id {
			return true
		}
		for _, v := range d.History {
			if v.Origin != nil && v.Origin.ID == id {
				return true
			}
		}
	}
	return false
}

type exchangeCommand struct {
	Action    string `json:"action"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	Key       string `json:"public_key,omitempty"`
	File      string `json:"file,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Review    string `json:"review,omitempty"`
}

type exchangeResult struct {
	Release *exchangeRelease `json:"release,omitempty"`
	Review  string           `json:"review,omitempty"`
	File    string           `json:"file,omitempty"`
	Applied bool             `json:"applied,omitempty"`
}

func (s *graphjinService) exchangeAction(ctx context.Context, ns string, cmd exchangeCommand) (exchangeResult, error) {
	var out exchangeResult
	c, err := s.loadExchange(ctx)
	if err != nil {
		return out, err
	}
	lib, err := s.blueprintLibrary(ctx, ns)
	if err != nil {
		return out, errExchange
	}
	item := c.find(cmd.ID)
	if cmd.Action == "inspect" || cmd.Action == "adopt" {
		r, e := c.available(cmd.ID)
		if e != nil {
			return out, e
		}
		out.Release = &r
		out.Review = s.blueprintProof(ctx, ns, "exchange-adopt", r, lib.version)
		if cmd.Action == "adopt" {
			if cmd.Review != out.Review {
				return exchangeResult{}, errExchange
			}
			_, e = s.saveBlueprintDraft(ctx, ns, blueprintDraft{File: r.Report, Imported: true, Origin: r.origin()})
			if e != nil {
				return exchangeResult{}, e
			}
			out.Applied = true
		}
		return out, nil
	}
	if cmd.Action == "report" {
		if item == nil || !s.canSaveBlueprint(ctx) || !slices.Contains([]string{"identity", "terms", "misleading", "unsafe"}, cmd.Reason) {
			return out, errExchange
		}
		if _, e := c.available(cmd.ID); e != nil && !lib.references(cmd.ID) {
			return out, errExchange
		}
		if !slices.Contains(item.Reports, cmd.Reason) {
			item.Reports = append(item.Reports, cmd.Reason)
			if e := s.saveExchange(ctx, c); e != nil {
				return out, e
			}
		}
		out.Applied = true
		return out, nil
	}
	if !s.installationAdmin(ctx) || !s.canManageBlueprint(ctx) {
		return out, errExchangeAdmin
	}
	return s.curateExchange(ctx, ns, c, lib, cmd, item)
}

// Publication and curation are distinct from account sharing. A portable
// review never contains the signing seed or an executable local binding.
func (s *graphjinService) curateExchange(ctx context.Context, ns string, c exchangeCatalog, lib blueprintLibrary, cmd exchangeCommand, item *exchangeListing) (exchangeResult, error) {
	var out exchangeResult
	var r exchangeRelease
	var signer ed25519.PrivateKey
	var err error
	switch cmd.Action {
	case "publish":
		if !blueprintID.MatchString(cmd.Publisher) || len(cmd.Publisher) > 48 {
			return out, errExchangeKey
		}
		// The private export gate excludes imports, forks and other owners.
		export, e := s.blueprintTransfer(ctx, ns, blueprintCommand{Action: "review", Name: cmd.Name})
		if e != nil {
			return out, errBlueprintExport
		}
		file, e := inspectBlueprintFile([]byte(export.File))
		if e != nil {
			return out, errExchangeFile
		}
		signer, err = s.exchangeSigner(ctx)
		if err != nil {
			return out, err
		}
		r = exchangeRelease{Format: exchangeFormat, Publisher: cmd.Publisher, Key: hex.EncodeToString(signer.Public().(ed25519.PublicKey)), Terms: exchangeTerms, Tests: exchangeTests, Version: 1, Report: file}
		if last := c.latest(cmd.Name); last != nil {
			if last.Owner != lib.key || last.Release.Report.Digest == file.Digest {
				return out, errExchange
			}
			r.Version = last.Release.Version + 1
		}
	case "curate":
		r, err = inspectExchangeFile([]byte(cmd.File))
		if err != nil {
			return out, err
		}
		if r.Publisher != cmd.Publisher || r.Key != cmd.Key {
			return out, errExchangeKey
		}
	case "withdraw":
		if item == nil || item.Owner != lib.key || item.Release.Withdrawn {
			return out, errExchange
		}
		signer, err = s.exchangeSigner(ctx)
		if err != nil || item.Release.Key != hex.EncodeToString(signer.Public().(ed25519.PublicKey)) {
			return out, errExchangeKey
		}
		r, err = inspectExchangeFile([]byte(item.Release.text()))
		if err != nil {
			return out, err
		}
		r.Withdrawn, r.Signature = true, ""
	case "hide", "download":
		if item == nil {
			return out, errExchange
		}
		r, err = inspectExchangeFile([]byte(item.Release.text()))
		if err != nil {
			return out, err
		}
		if cmd.Action == "download" {
			if item.Hidden && !r.Withdrawn {
				return out, errExchange
			}
			out.File = r.text()
			return out, nil
		}
		if item.Hidden || r.Withdrawn {
			return out, errExchange
		}
	default:
		return out, errExchange
	}
	name := r.Report.Blueprint.Name
	existing := c.find(r.origin().ID)
	// Pin one publisher identity per key, and one publisher and template
	// per name. Reject rollback, conflicting versions and replay after removal.
	for _, l := range c.Items {
		p := l.Release
		if (p.Key == r.Key) != (p.Publisher == r.Publisher) {
			return out, errExchangeKey
		}
		if p.Report.Blueprint.Name != name {
			continue
		}
		if p.Key != r.Key || p.Report.Template != r.Report.Template {
			return out, errExchangeKey
		}
		if cmd.Action == "hide" {
			continue
		}
		if p.Version == r.Version {
			if existing == nil || !r.Withdrawn || existing.Release.Withdrawn {
				return out, errExchange
			}
		} else if p.Version > r.Version && !r.Withdrawn {
			return out, errExchange
		}
	}
	out.Release = &r
	out.Review = s.blueprintProof(ctx, ns, "external-publication", cmd.Action, c.version, lib.version, r)
	if cmd.Review == "" {
		return out, nil
	}
	if cmd.Review != out.Review || !s.installationAdmin(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return exchangeResult{}, errExchange
	}
	if signer != nil {
		if cmd.Action == "publish" {
			owner, _ := artifactUserID(ctx)
			if _, _, _, e := skillPublicationState("publish", true, s.installationAdmin(ctx), "", annotationTierObserved, owner); e != nil {
				return exchangeResult{}, errExchangeAdmin
			}
		}
		r.Signature = hex.EncodeToString(ed25519.Sign(signer, r.payload()))
		if _, e := inspectExchangeFile([]byte(r.text())); e != nil {
			return exchangeResult{}, e
		}
		out.File = r.text()
	}
	now := time.Now().UTC()
	if existing == nil {
		l := exchangeListing{Release: r, At: now, Actor: lib.key}
		if cmd.Action == "publish" {
			l.Owner = lib.key
		}
		c.Items = append(c.Items, l)
		existing = &c.Items[len(c.Items)-1]
	}
	if cmd.Action == "hide" {
		existing.Hidden = true
	}
	if r.Withdrawn {
		existing.Release = r
	}
	if existing.Hidden || r.Withdrawn {
		existing.RemovedAt = &now
		existing.RemovedBy = lib.key
	}
	if err := s.saveExchange(ctx, c); err != nil {
		return exchangeResult{}, err
	}
	out.Applied = true
	return out, nil
}

func sameBlueprintOrigin(a, b *blueprintOrigin) bool {
	return a == b || a != nil && b != nil && *a == *b
}
