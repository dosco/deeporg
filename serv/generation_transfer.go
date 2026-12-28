package serv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// One active hash per configuration. A crashed uploader leaves only expiring
// staging data. The existing fenced activation swaps the whole hash before
// publishing its ID. Readers include the ID in every field, so concurrent
// activation cannot mix generations.
const generationPartSize = 1 << 20

var stagePart = redis.NewScript(`
if redis.call("get", KEYS[2]) ~= ARGV[3] then return redis.error_reply("generation lease lost") end
-- A large vector upload can take longer than the original build lease.
if redis.call("pttl", KEYS[2]) < 10000 then redis.call("pexpire", KEYS[2], 30000) end
redis.call("hset", KEYS[1], ARGV[1], ARGV[2])
redis.call("expire", KEYS[1], 300)
return 1`)

func generationNameOK(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func stageGeneration(ctx context.Context, r redis.UniversalClient, prefix, id string, lease discoveryLease, manifest []byte, fs assetStore, dir string, files []discoveryGenerationFile) (string, error) {
	key := prefix + ":staging:" + hashString(lease.value+id)
	put := func(field string, b []byte) error {
		return stagePart.Run(ctx, r, []string{key, prefix + ":lease"}, id+":"+field, b, lease.value).Err()
	}
	for _, f := range files {
		if !generationNameOK(f.Name) {
			return "", errors.New("invalid generation file")
		}
		b, err := fs.Get(path.Join(dir, f.Name))
		if err != nil {
			return "", err
		}
		if err = checkGenerationFile(f, b); err != nil {
			return "", err
		}
		for offset := 0; offset < len(b); offset += generationPartSize {
			if err = put(fmt.Sprintf("%s:%d", f.Name, offset), b[offset:min(len(b), offset+generationPartSize)]); err != nil {
				return "", err
			}
		}
	}
	return key, put("manifest", manifest)
}

func checkGenerationFile(f discoveryGenerationFile, b []byte) error {
	sum := sha256.Sum256(b)
	if len(b) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
		return fmt.Errorf("invalid generation file %q", f.Name)
	}
	return nil
}

func fetchGeneration(r redis.UniversalClient, prefix, id string, fs assetStore, dir string, parse func([]byte) ([]discoveryGenerationFile, error)) error {
	if !generationNameOK(id) {
		return errors.New("invalid generation ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	get := func(field string) ([]byte, error) { return r.HGet(ctx, prefix+":bundle", id+":"+field).Bytes() }
	manifest, err := get("manifest")
	if err != nil {
		return err
	}
	files, err := parse(manifest)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !generationNameOK(f.Name) || f.Name == "manifest.json" || f.Size < 0 {
			return errors.New("invalid generation filename or size")
		}
		var b []byte
		for len(b) < f.Size {
			part, e := get(fmt.Sprintf("%s:%d", f.Name, len(b)))
			if e != nil {
				return e
			}
			if len(part) != min(f.Size-len(b), generationPartSize) {
				return errors.New("truncated generation part")
			}
			b = append(b, part...)
		}
		if err = checkGenerationFile(f, b); err != nil {
			return err
		}
		if err = fs.Put(path.Join(dir, f.Name), b); err != nil {
			return err
		}
	}
	return fs.Put(path.Join(dir, "manifest.json"), manifest)
}

func (m semanticIndexManifest) transferFiles() []discoveryGenerationFile {
	return []discoveryGenerationFile{{Name: "documents.json", Size: m.MapSize, SHA256: m.MapSHA256}, {Name: "vectors.f32", Size: m.VectorsSize, SHA256: m.VectorsSHA256}}
}
