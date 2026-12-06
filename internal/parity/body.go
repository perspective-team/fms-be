package parity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DataDir is the folder of upload files inside the cases folder; body_file and multipart paths are relative to
// it. LoadCases does not read it for cases.
const DataDir = "data"

const (
	typeJSON  = "application/json"
	typeDXF   = "application/dxf"
	typeOctet = "application/octet-stream"
)

// bodyKinds fails when a request names more than one of body, body_file and multipart.
func bodyKinds(hasBody bool, file string, mp map[string]string) error {
	if b2i(hasBody)+b2i(file != "")+b2i(mp != nil) > 1 {
		return errors.New("use at most one of body, body_file and multipart")
	}
	if mp != nil && len(mp) == 0 {
		return errors.New("multipart needs at least one field")
	}
	return nil
}

// resolveFiles turns the data file names of the case and its steps into paths under dataDir. It fails on a name
// that leaves the folder and on a file that does not exist, so a typo shows up in `parity check`, not mid run.
func (c *Case) resolveFiles(dataDir string) error {
	if err := resolveRequest(dataDir, &c.BodyFile, c.Multipart); err != nil {
		return err
	}
	for i := range c.Steps {
		if err := resolveRequest(dataDir, &c.Steps[i].BodyFile, c.Steps[i].Multipart); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

func resolveRequest(dataDir string, file *string, mp map[string]string) error {
	if *file != "" {
		p, err := dataPath(dataDir, *file)
		if err != nil {
			return fmt.Errorf("body_file: %w", err)
		}
		*file = p
	}
	for field, name := range mp {
		p, err := dataPath(dataDir, name)
		if err != nil {
			return fmt.Errorf("multipart %s: %w", field, err)
		}
		mp[field] = p
	}
	return nil
}

func dataPath(dir, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("%q must be a path inside %s", name, dir)
	}
	p := filepath.Join(dir, name)
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return "", fmt.Errorf("data file %q is missing (looked in %s)", name, dir)
	}
	return p, nil
}

// partType is the Content-Type of an uploaded file part, from the extension.
func partType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".xlsx":
		return XLSXContentType
	case ".dxf":
		return typeDXF
	}
	return typeOctet
}

// body builds the request body and its default Content-Type ("" when headers must provide it).
func (s Step) body() (io.Reader, string, error) {
	switch {
	case s.Body != nil:
		b, err := json.Marshal(s.Body)
		return bytes.NewReader(b), typeJSON, err
	case s.BodyFile != "":
		b, err := os.ReadFile(s.BodyFile) //nolint:gosec // resolved under the cases data folder by LoadCases
		return bytes.NewReader(b), "", err
	case len(s.Multipart) > 0:
		return s.multipartBody()
	}
	return nil, "", nil
}

func (s Step) multipartBody() (io.Reader, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fields := make([]string, 0, len(s.Multipart))
	for f := range s.Multipart {
		fields = append(fields, f)
	}
	slices.Sort(fields) // same part order on both sides
	for _, field := range fields {
		path := s.Multipart[field]
		b, err := os.ReadFile(path) //nolint:gosec // resolved under the cases data folder by LoadCases
		if err != nil {
			return nil, "", err
		}
		name := filepath.Base(path)
		part, err := w.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {mime.FormatMediaType("form-data", map[string]string{"name": field, "filename": name})},
			headerContentType:     {partType(name)},
		})
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(b); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return &buf, w.FormDataContentType(), nil
}
