package serv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

const (
	exchangeKind   = "blueprint_exchange"
	exchangeFormat = "deeporg.exchange/v1"
	exchangeTerms  = "Use and adapt privately. Redistribute only the unchanged signed release with publisher attribution."
	exchangeTests  = "deeporg.report/v1: equality, above maximum, cutoff buckets"
)

var (
	errExchange     = errors.New("The Exchange release or review changed. Refresh the catalog and check it again.")
	errExchangeFile = errors.New("This release failed its signature, compatibility or example checks.")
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

func sameBlueprintOrigin(a, b *blueprintOrigin) bool {
	return a == b || a != nil && b != nil && *a == *b
}
