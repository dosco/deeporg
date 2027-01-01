package serv

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var errDocumentFile = errors.New("use PNG, JPEG, GIF, WebP, PDF, TXT or CSV files up to 4 MiB per edit")

const documentUploadType = "application/vnd.deeporg.document-upload+json"

func validDocumentUpload(f gjagent.DocumentFile, data string) bool {
	if !f.Valid() || len(data) != base64.StdEncoding.EncodedLen(f.Size) {
		return false
	}
	body, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(body) != f.Size {
		return false
	}
	ext := strings.ToLower(path.Ext(f.Name))
	allowed := map[string]string{".png": "image/png", ".jpeg": "image/jpeg", ".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".pdf": "application/pdf", ".txt": "text/plain", ".csv": "text/csv"}
	if allowed[ext] != f.Type {
		return false
	}
	if strings.HasPrefix(f.Type, "text/") {
		return utf8.Valid(body) && !bytes.ContainsRune(body, 0)
	}
	if http.DetectContentType(body) != f.Type {
		return false
	}
	if f.Type == "application/pdf" || f.Type == "image/webp" {
		return true
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(body))
	return err == nil && config.Width > 0 && config.Height > 0 && int64(config.Width)*int64(config.Height) <= 40000000
}

// Resolve existing references against the preceding revision, not a global
// file catalog. Even an editor who knows an old ID cannot reattach a file
// removed before they were granted access. Restore has its own authorized read.
func (s *graphjinService) checkDocumentFiles(ctx context.Context, v documentView) error {
	files := v.Document.Files()
	people := documentPeople(v.Document)
	if v.restored || len(files) == 0 && len(v.uploads) == 0 && len(people) == 0 {
		return nil
	}
	var previous map[string]gjagent.DocumentFile
	if v.Document.Revision > 1 {
		prior, err := s.documentRevision(ctx, v.Document.ID, v.Document.Revision-1)
		if err != nil {
			return err
		}
		previous = prior.Document.Files()
		for person := range documentPeople(prior.Document) {
			delete(people, person)
		}
	}
	for person := range people {
		if !validAccountEmail(normalizeEmail(person.email)) {
			return errShareRecipient
		}
		id, _, err := s.documentRecipient(ctx, person.email, "")
		if err != nil || id != person.member {
			return errShareRecipient
		}
	}
	total := 0
	for id, data := range v.uploads {
		f, ok := files[id]
		total += f.Size
		if !ok || total > 4<<20 || previous[id].ID != "" || !validDocumentUpload(f, data) {
			return errDocumentFile
		}
	}
	for id, file := range files {
		if _, newFile := v.uploads[id]; !newFile && previous[id] != file {
			return errDocumentFile
		}
	}
	return nil
}

func (s *graphjinService) readDocumentFile(ctx context.Context, v documentView, c documentCommand) (any, error) {
	if c.Revision < 1 || v.Document.Files()[c.File].ID == "" || isAgentCaller(ctx) {
		return nil, errDocumentAccess
	}
	if c.Capture != "" {
		if v.Access.Role != docOwner && v.Access.Role != docReport {
			return nil, errDocumentAccess
		}
		if _, err := s.openCapture(ctx, v, c.Capture); err != nil {
			return nil, errDocumentAccess
		}
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_files", "payload").Where(
		gql.Eq("account_id", workAccountID(ctx)), gql.Eq("owner_id", v.Access.owner), gql.Eq("document_id", c.ID), gql.Eq("id", c.ID+"-"+c.File)).Limit(1))
	if err != nil || len(rows) != 1 {
		return nil, errDocumentAccess
	}
	s.recordWorkspaceUsage(ctx, "file", "", core.SourceUse{Source: "Document files"})
	return map[string]string{"data": stringMapValue(rows[0], "payload")}, nil
}

type documentPerson struct{ email, member string }

func documentPeople(d gjagent.WorkDocument) map[documentPerson]bool {
	people := map[documentPerson]bool{}
	for _, b := range d.Blocks {
		if b.Records == nil {
			continue
		}
		for _, r := range b.Records.Rows {
			for _, c := range r.Cells {
				if c.Member != "" {
					people[documentPerson{c.Text, c.Member}] = true
				}
			}
		}
	}
	return people
}
