package kube

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	yamlv3 "go.yaml.in/yaml/v3"

	"nodus/internal/security"
)

const (
	MaxHelmChartBytes  = 1 << 20  // 1 MiB decoded .tgz
	MaxHelmValuesBytes = 64 << 10 // 64 KiB UTF-8 YAML overrides

	maxHelmChartUncompressedBytes = 8 << 20
	maxHelmChartEntries           = 256
	maxHelmChartFileBytes         = 2 << 20
	maxHelmChartPathLen           = 256
	maxHelmChartPathDepth         = 16
	maxHelmChartYAMLBytes         = 64 << 10
	maxHelmChartSchemaBytes       = 256 << 10
	maxHelmChartJSONDepth         = 32
	maxHelmValuesNodes            = 4096
)

var (
	helmChartNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	helmGzipMagic        = []byte{0x1f, 0x8b, 0x08}
)

type countingLimitReader struct {
	r     io.Reader
	limit int64
	read  int64
}

func (c *countingLimitReader) Read(p []byte) (int, error) {
	remaining := c.limit - c.read
	if remaining <= 0 {
		// Probe one byte to distinguish exact limit from overflow.
		var probe [1]byte
		n, err := c.r.Read(probe[:])
		if n > 0 {
			c.read += int64(n)
			return 0, errHelmChartTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

var errHelmChartTooLarge = security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Helm chart archive exceeds safe limits")

func invalidHelmChart(msg string) error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, msg)
}

func invalidHelmValues(msg string) error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, msg)
}

// DecodeAndValidateHelmChart decodes a base64-encoded packaged Helm chart (.tgz)
// and validates its gzip/tar envelope, paths, member types/limits, Chart.yaml,
// absence of dependencies and nested archives, and absence of external JSON schema refs.
func DecodeAndValidateHelmChart(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, invalidHelmChart("Helm chart archive is required")
	}
	if strings.ContainsAny(encoded, "\r\n \t") {
		return nil, invalidHelmChart("Invalid base64 encoding for Helm chart archive")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(MaxHelmChartBytes) {
		return nil, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Helm chart archive exceeds 1 MiB")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, invalidHelmChart("Invalid base64 encoding for Helm chart archive")
	}
	if len(raw) == 0 {
		return nil, invalidHelmChart("Helm chart archive is empty")
	}
	if len(raw) > MaxHelmChartBytes {
		return nil, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Helm chart archive exceeds 1 MiB")
	}
	if err := validateHelmChartArchive(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func validateHelmChartArchive(raw []byte) error {
	if !bytes.HasPrefix(raw, helmGzipMagic) {
		return invalidHelmChart("Helm chart must be a gzip-compressed tar archive (.tgz)")
	}
	br := bufio.NewReader(bytes.NewReader(raw))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return invalidHelmChart("Invalid gzip Helm chart archive")
	}
	gz.Multistream(false)
	defer gz.Close()

	limited := &countingLimitReader{r: gz, limit: maxHelmChartUncompressedBytes}
	tr := tar.NewReader(limited)

	seenPaths := make(map[string]struct{})
	files := make(map[string]struct{})
	dirs := make(map[string]struct{})
	var rootDir string
	var rootChartYAML []byte
	var entries int
	subChartYAMLs := make(map[string][]byte)
	reqYAMLs := make(map[string][]byte)
	lockYAMLs := make(map[string][]byte)
	schemas := make(map[string][]byte)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err == errHelmChartTooLarge {
			return errHelmChartTooLarge
		}
		if err != nil {
			return invalidHelmChart("Invalid tar Helm chart archive")
		}
		entries++
		if entries > maxHelmChartEntries {
			return errHelmChartTooLarge
		}
		isDir := hdr.Typeflag == tar.TypeDir
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && !isDir {
			return invalidHelmChart("Helm chart archive may contain only regular files and directories")
		}
		if hdr.Size < 0 || hdr.Size > maxHelmChartFileBytes || (isDir && hdr.Size != 0) {
			return invalidHelmChart("Helm chart archive contains an entry with an invalid size")
		}
		cleanPath, segs, err := validateChartEntryPath(hdr.Name, isDir)
		if err != nil {
			return err
		}
		if rootDir == "" {
			rootDir = segs[0]
			if len(rootDir) > 128 || !helmChartNamePattern.MatchString(rootDir) {
				return invalidHelmChart("Helm chart root directory name is invalid")
			}
		} else if segs[0] != rootDir {
			return invalidHelmChart("Helm chart archive must contain a single top-level directory")
		}

		lowerPath := strings.ToLower(cleanPath)
		if _, exists := seenPaths[lowerPath]; exists {
			return invalidHelmChart("Helm chart archive contains duplicate paths")
		}
		seenPaths[lowerPath] = struct{}{}

		// Check ancestor paths do not conflict with existing regular files.
		for i := 1; i < len(segs); i++ {
			ancestor := strings.ToLower(strings.Join(segs[:i], "/"))
			if _, isFile := files[ancestor]; isFile {
				return invalidHelmChart("Helm chart archive contains conflicting file and directory paths")
			}
			dirs[ancestor] = struct{}{}
		}
		if isDir {
			dirs[lowerPath] = struct{}{}
		} else {
			if _, isExistingDir := dirs[lowerPath]; isExistingDir {
				return invalidHelmChart("Helm chart archive contains conflicting file and directory paths")
			}
			files[lowerPath] = struct{}{}
		}

		// Relative path beneath the top-level chart directory.
		rel := ""
		if len(segs) > 1 {
			rel = strings.Join(segs[1:], "/")
		}
		lowerRel := strings.ToLower(rel)

		if !isDir && isNestedChartArchive(lowerRel) {
			return invalidHelmChart("Nested chart archives are not supported")
		}

		// Drain/read file payload to enforce exact size and total uncompressed cap.
		var content []byte
		if !isDir {
			if needsInspection(lowerRel) {
				capBytes := int64(maxHelmChartYAMLBytes)
				if strings.HasSuffix(lowerRel, ".schema.json") {
					capBytes = maxHelmChartSchemaBytes
				}
				if hdr.Size > capBytes {
					return invalidHelmChart("Helm chart metadata or schema file exceeds safe size limit")
				}
				content, err = readExactLimited(tr, hdr.Size, capBytes)
			} else {
				err = discardExact(tr, hdr.Size)
			}
			if err == errHelmChartTooLarge {
				return errHelmChartTooLarge
			}
			if err != nil {
				return invalidHelmChart("Invalid tar entry content in Helm chart archive")
			}
		}

		if isDir {
			continue
		}
		base := path.Base(lowerRel)
		switch {
		case rel == "Chart.yaml":
			rootChartYAML = content
		case strings.HasPrefix(lowerRel, "charts/") && base == "chart.yaml":
			subChartYAMLs[rel] = content
		case base == "requirements.yaml":
			reqYAMLs[rel] = content
		case base == "chart.lock":
			lockYAMLs[rel] = content
		case strings.HasSuffix(lowerRel, ".schema.json"):
			schemas[rel] = content
		}
	}

	// Drain remaining gzip padding / EOF trailer to verify CRC/ISIZE and uncompressed cap.
	if err := discardGzipRemainder(limited); err != nil {
		if err == errHelmChartTooLarge {
			return errHelmChartTooLarge
		}
		return invalidHelmChart("Invalid gzip trailer in Helm chart archive")
	}
	if err := gz.Close(); err != nil {
		return invalidHelmChart("Invalid gzip Helm chart archive")
	}
	// Reject trailing bytes appended after the single gzip stream.
	if _, err := br.ReadByte(); err != io.EOF {
		return invalidHelmChart("Helm chart archive contains unexpected trailing data")
	}

	if len(rootChartYAML) == 0 {
		return invalidHelmChart("Helm chart is missing Chart.yaml")
	}
	if err := validateChartYAML(rootChartYAML, true); err != nil {
		return err
	}
	for _, sub := range subChartYAMLs {
		if err := validateChartYAML(sub, false); err != nil {
			return err
		}
	}
	for _, req := range reqYAMLs {
		if err := validateNoDependenciesYAML(req, "Chart requirements are not supported"); err != nil {
			return err
		}
	}
	for _, lock := range lockYAMLs {
		if err := validateNoDependenciesYAML(lock, "Chart dependencies in Chart.lock are not supported"); err != nil {
			return err
		}
	}
	for _, schema := range schemas {
		if err := validateChartSchemaJSON(schema); err != nil {
			return err
		}
	}
	return nil
}

func validateChartEntryPath(raw string, isDir bool) (string, []string, error) {
	if raw == "" || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", nil, invalidHelmChart("Helm chart archive contains an invalid path")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", nil, invalidHelmChart("Helm chart archive contains control characters in a path")
		}
	}
	if strings.HasPrefix(raw, "/") {
		return "", nil, invalidHelmChart("Helm chart archive must not contain absolute paths")
	}
	trimmed := raw
	if strings.HasSuffix(raw, "/") {
		if !isDir {
			return "", nil, invalidHelmChart("Helm chart archive contains an invalid file path")
		}
		trimmed = strings.TrimSuffix(raw, "/")
	}
	if trimmed == "" || len(trimmed) > maxHelmChartPathLen {
		return "", nil, invalidHelmChart("Helm chart archive contains an invalid path length")
	}
	clean := path.Clean(trimmed)
	if clean != trimmed {
		return "", nil, invalidHelmChart("Helm chart archive contains a non-canonical or traversal path")
	}
	segs := strings.Split(clean, "/")
	if len(segs) == 0 || len(segs) > maxHelmChartPathDepth {
		return "", nil, invalidHelmChart("Helm chart archive exceeds maximum directory depth")
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsRune(seg, ':') || strings.TrimSpace(seg) == "" {
			return "", nil, invalidHelmChart("Helm chart archive contains an unsafe path segment")
		}
	}
	return clean, segs, nil
}

func isNestedChartArchive(lowerRel string) bool {
	if !strings.HasPrefix(lowerRel, "charts/") {
		return false
	}
	return strings.HasSuffix(lowerRel, ".tgz") || strings.HasSuffix(lowerRel, ".tar.gz") || strings.HasSuffix(lowerRel, ".tar")
}

func needsInspection(lowerRel string) bool {
	base := path.Base(lowerRel)
	return base == "chart.yaml" || base == "requirements.yaml" || base == "chart.lock" || strings.HasSuffix(lowerRel, ".schema.json")
}

func readExactLimited(r io.Reader, size, maxBytes int64) ([]byte, error) {
	if size > maxBytes {
		return nil, errHelmChartTooLarge
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	// Ensure no extra bytes remain on the tar entry reader.
	var probe [1]byte
	if n, err := r.Read(probe[:]); n > 0 {
		return nil, invalidHelmChart("Helm chart entry length mismatch")
	} else if err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

func discardExact(r io.Reader, size int64) error {
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return err
	}
	if n != size {
		return invalidHelmChart("Helm chart entry length mismatch")
	}
	return nil
}

func discardGzipRemainder(r *countingLimitReader) error {
	var buf [4096]byte
	for {
		_, err := r.Read(buf[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func decodeSingleYAMLMapping(data []byte, maxNodes int) (*yamlv3.Node, error) {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, invalidHelmChart("Invalid UTF-8 in YAML document")
	}
	var doc yamlv3.Node
	dec := yamlv3.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yamlv3.MappingNode {
		return nil, invalidHelmValues("Expected a single YAML mapping object")
	}
	if err := dec.Decode(new(yamlv3.Node)); err != io.EOF {
		return nil, invalidHelmValues("Provide a single YAML document")
	}
	if !safeActionYAML(&doc, 0) {
		return nil, invalidHelmValues("YAML must not contain aliases, anchors, tags, merge keys or duplicate keys")
	}
	if countYAMLNodes(&doc, maxNodes+1) > maxNodes {
		return nil, invalidHelmValues("YAML document exceeds complexity limits")
	}
	return doc.Content[0], nil
}

func countYAMLNodes(n *yamlv3.Node, limit int) int {
	if n == nil {
		return 0
	}
	count := 1
	for _, child := range n.Content {
		if count >= limit {
			return count
		}
		count += countYAMLNodes(child, limit-count)
	}
	return count
}

func validateChartYAML(data []byte, isRoot bool) error {
	root, err := decodeSingleYAMLMapping(data, maxHelmValuesNodes)
	if err != nil {
		return invalidHelmChart("Chart.yaml must be a single valid YAML mapping")
	}
	var apiVersion, name, version, chartType string
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		switch k.Value {
		case "apiVersion":
			if v.Kind != yamlv3.ScalarNode || v.Tag != "!!str" {
				return invalidHelmChart("Chart.yaml apiVersion must be a string")
			}
			apiVersion = v.Value
		case "name":
			if v.Kind != yamlv3.ScalarNode || v.Tag != "!!str" {
				return invalidHelmChart("Chart.yaml name must be a string")
			}
			name = v.Value
		case "version":
			if v.Kind != yamlv3.ScalarNode || v.Tag != "!!str" {
				return invalidHelmChart("Chart.yaml version must be a string")
			}
			version = v.Value
		case "type":
			if v.Kind != yamlv3.ScalarNode || v.Tag != "!!str" {
				return invalidHelmChart("Chart.yaml type must be a string")
			}
			chartType = v.Value
		case "dependencies":
			if err := ensureEmptyDependenciesNode(v, "Chart dependencies are not supported"); err != nil {
				return err
			}
		}
	}
	if apiVersion != "v1" && apiVersion != "v2" {
		return invalidHelmChart("Chart.yaml apiVersion must be v1 or v2")
	}
	if name == "" || len(name) > 128 || !helmChartNamePattern.MatchString(name) {
		return invalidHelmChart("Chart.yaml name is invalid")
	}
	if version == "" || len(version) > 128 || strings.ContainsFunc(version, func(r rune) bool { return unicode.IsSpace(r) || r < 0x20 || r == 0x7f }) {
		return invalidHelmChart("Chart.yaml version is invalid")
	}
	if isRoot && chartType != "" && chartType != "application" {
		return invalidHelmChart("Only application Helm charts can be installed or upgraded")
	}
	return nil
}

func validateNoDependenciesYAML(data []byte, msg string) error {
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	root, err := decodeSingleYAMLMapping(data, maxHelmValuesNodes)
	if err != nil {
		return invalidHelmChart(msg)
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "dependencies" {
			return ensureEmptyDependenciesNode(root.Content[i+1], msg)
		}
	}
	return nil
}

func ensureEmptyDependenciesNode(n *yamlv3.Node, msg string) error {
	if n.Kind == yamlv3.ScalarNode && n.Tag == "!!null" {
		return nil
	}
	if n.Kind == yamlv3.SequenceNode && len(n.Content) == 0 {
		return nil
	}
	return invalidHelmChart(msg)
}

func validateChartSchemaJSON(data []byte) error {
	if !utf8.Valid(data) {
		return invalidHelmChart("Chart JSON schema must be valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return invalidHelmChart("Chart JSON schema is invalid")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return invalidHelmChart("Chart JSON schema must be a JSON object")
	}
	if err := walkSchemaObject(dec, 1, false); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return invalidHelmChart("Chart JSON schema contains trailing data")
	}
	return nil
}

func isSchemaNameMapKey(key string) bool {
	switch key {
	case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies":
		return true
	default:
		return false
	}
}

func walkSchemaObject(dec *json.Decoder, depth int, isNameMap bool) error {
	if depth > maxHelmChartJSONDepth {
		return invalidHelmChart("Chart JSON schema exceeds nesting limit")
	}
	seen := make(map[string]struct{})
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return invalidHelmChart("Chart JSON schema is invalid")
		}
		key, ok := keyTok.(string)
		if !ok {
			return invalidHelmChart("Chart JSON schema contains a non-string key")
		}
		if _, dup := seen[key]; dup {
			return invalidHelmChart("Chart JSON schema contains duplicate keys")
		}
		seen[key] = struct{}{}
		keyword := key
		if isNameMap {
			keyword = ""
		}
		if err := walkSchemaValue(dec, keyword, depth+1); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return invalidHelmChart("Chart JSON schema is invalid")
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return invalidHelmChart("Chart JSON schema is malformed")
	}
	return nil
}

func walkSchemaArray(dec *json.Decoder, depth int) error {
	if depth > maxHelmChartJSONDepth {
		return invalidHelmChart("Chart JSON schema exceeds nesting limit")
	}
	for dec.More() {
		if err := walkSchemaValue(dec, "", depth+1); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return invalidHelmChart("Chart JSON schema is invalid")
	}
	if d, ok := endTok.(json.Delim); !ok || d != ']' {
		return invalidHelmChart("Chart JSON schema is malformed")
	}
	return nil
}

func walkSchemaValue(dec *json.Decoder, key string, depth int) error {
	if depth > maxHelmChartJSONDepth {
		return invalidHelmChart("Chart JSON schema exceeds nesting limit")
	}
	tok, err := dec.Token()
	if err != nil {
		return invalidHelmChart("Chart JSON schema is invalid")
	}
	if d, ok := tok.(json.Delim); ok {
		switch d {
		case '{':
			if isSchemaRefKey(key) || key == "$id" || key == "id" || key == "$schema" {
				return invalidHelmChart("Chart JSON schema reference keyword must be a string")
			}
			return walkSchemaObject(dec, depth, isSchemaNameMapKey(key))
		case '[':
			if isSchemaRefKey(key) || key == "$id" || key == "id" || key == "$schema" {
				return invalidHelmChart("Chart JSON schema reference keyword must be a string")
			}
			return walkSchemaArray(dec, depth)
		default:
			return invalidHelmChart("Chart JSON schema is malformed")
		}
	}
	switch {
	case isSchemaRefKey(key):
		ref, ok := tok.(string)
		if !ok || !isLocalSchemaRef(ref) {
			return invalidHelmChart("External JSON schema references are not allowed")
		}
	case key == "$id" || key == "id":
		id, ok := tok.(string)
		if !ok || !isSafeSchemaID(id) {
			return invalidHelmChart("External JSON schema identifiers are not allowed")
		}
	case key == "$schema":
		schemaURI, ok := tok.(string)
		if !ok || !isAllowedSchemaURI(schemaURI) {
			return invalidHelmChart("Unsupported JSON schema URI")
		}
	}
	return nil
}

func isSchemaRefKey(key string) bool {
	return key == "$ref" || key == "$dynamicRef" || key == "$recursiveRef"
}

func isLocalSchemaRef(ref string) bool {
	if !strings.HasPrefix(ref, "#") || strings.Contains(ref, "://") || strings.ContainsRune(ref, '\\') || strings.Contains(ref, "..") {
		return false
	}
	return !strings.ContainsFunc(ref, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func isSafeSchemaID(id string) bool {
	if id == "" || strings.HasPrefix(id, "#") {
		return !strings.Contains(id, "..") && !strings.ContainsRune(id, '\\')
	}
	if strings.Contains(id, ":") || strings.HasPrefix(id, "/") || strings.ContainsRune(id, '\\') || strings.Contains(id, "..") {
		return false
	}
	return !strings.ContainsFunc(id, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func isAllowedSchemaURI(uri string) bool {
	return uri == "" ||
		strings.HasPrefix(uri, "#") ||
		strings.HasPrefix(uri, "https://json-schema.org/") ||
		strings.HasPrefix(uri, "http://json-schema.org/")
}

// ValidateHelmValuesYAML validates user-supplied YAML overrides:
// bounded to 64 KiB UTF-8, single YAML mapping (or empty/comment-only),
// no anchors, aliases, explicit tags, merge keys, duplicate keys, or excessive complexity.
// Returns hasValues=true when the input contains non-comment YAML content to write to disk.
func ValidateHelmValuesYAML(input string) (bool, error) {
	if len(input) > MaxHelmValuesBytes {
		return false, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Helm values overrides exceed 64 KiB")
	}
	if !utf8.ValidString(input) || strings.ContainsRune(input, 0) {
		return false, invalidHelmValues("Helm values overrides must be valid UTF-8")
	}
	if strings.TrimSpace(input) == "" {
		return false, nil
	}
	var doc yamlv3.Node
	dec := yamlv3.NewDecoder(strings.NewReader(input))
	err := dec.Decode(&doc)
	if err == io.EOF {
		// Comment-only YAML document.
		return false, nil
	}
	if err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yamlv3.MappingNode {
		return false, invalidHelmValues("Helm values overrides must be a single YAML mapping object")
	}
	if err := dec.Decode(new(yamlv3.Node)); err != io.EOF {
		return false, invalidHelmValues("Provide a single YAML values document")
	}
	if !safeActionYAML(&doc, 0) {
		return false, invalidHelmValues("Helm values must not contain aliases, anchors, tags, merge keys or duplicate keys")
	}
	if countYAMLNodes(&doc, maxHelmValuesNodes+1) > maxHelmValuesNodes {
		return false, invalidHelmValues("Helm values document exceeds complexity limits")
	}
	return true, nil
}
