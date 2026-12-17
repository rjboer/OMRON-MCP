package sysmac

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type slwdField struct {
	key, value string
	hasEquals  bool
}
type slwdLine struct {
	raw      string
	ending   string
	fields   []slwdField
	native   bool
	variable *SLWDVariable
	modified bool
	deleted  bool
}

// SLWDDocument preserves unchanged records byte-for-byte and re-encodes only changed records.
type SLWDDocument struct {
	lines         []slwdLine
	defaultEnding string
}
type slwdSourceLine struct{ raw, ending string }

func ParseSLWDDocument(data []byte) (SLWDDocument, error) {
	doc := SLWDDocument{defaultEnding: "\n"}
	for _, source := range splitSLWDLines(data) {
		line := slwdLine{raw: source.raw, ending: source.ending}
		if source.ending != "" && doc.defaultEnding == "\n" {
			doc.defaultEnding = source.ending
		}
		trimmed := strings.TrimSpace(source.raw)
		if strings.HasPrefix(trimmed, "++D=") || strings.HasPrefix(trimmed, "+++D=") {
			variable, fields, native, err := parseSLWDVariableLine(source.raw)
			if err != nil {
				return SLWDDocument{}, err
			}
			line.variable, line.fields, line.native = &variable, fields, native
		}
		doc.lines = append(doc.lines, line)
	}
	return doc, nil
}

func splitSLWDLines(data []byte) []slwdSourceLine {
	if len(data) == 0 {
		return nil
	}
	var lines []slwdSourceLine
	start := 0
	for index := 0; index < len(data); index++ {
		if data[index] != '\r' && data[index] != '\n' {
			continue
		}
		end, ending := index, string(data[index])
		if data[index] == '\r' && index+1 < len(data) && data[index+1] == '\n' {
			ending = "\r\n"
			index++
		}
		lines = append(lines, slwdSourceLine{raw: string(data[start:end]), ending: ending})
		start = index + 1
	}
	if start < len(data) {
		lines = append(lines, slwdSourceLine{raw: string(data[start:])})
	}
	return lines
}

func (d SLWDDocument) Variables() []SLWDVariable {
	var result []SLWDVariable
	for _, line := range d.lines {
		if !line.deleted && line.variable != nil {
			result = append(result, *line.variable)
		}
	}
	return result
}

func (d *SLWDDocument) AddVariable(variable SLWDVariable) error {
	if variable.Name == "" || variable.Type == "" {
		return errors.New("SLWD variable name and type are required")
	}
	if d.findVariable(variable.Name) >= 0 {
		return fmt.Errorf("SLWD variable %q already exists", variable.Name)
	}
	if variable.Group == "" {
		variable.Group = "VAR"
	}
	fields := []slwdField{{key: "++D", value: variable.Type, hasEquals: true}, {key: "N", value: variable.Name, hasEquals: true}}
	appendOptionalField(&fields, "IV", variable.InitialValue)
	appendOptionalField(&fields, "G", variable.Group)
	appendOptionalField(&fields, "Com", variable.Comment)
	appendAttributeFields(&fields, variable.Attributes)
	d.lines = append(d.lines, slwdLine{fields: fields, variable: cloneSLWDVariable(variable), modified: true, ending: d.defaultEnding})
	return nil
}

func (d *SLWDDocument) UpdateVariable(variable SLWDVariable) error {
	if variable.Name == "" {
		return errors.New("SLWD variable name is required")
	}
	index := d.findVariable(variable.Name)
	if index < 0 {
		return fmt.Errorf("SLWD variable %q not found", variable.Name)
	}
	line := &d.lines[index]
	before := append([]slwdField(nil), line.fields...)
	if variable.Type != "" {
		setSLWDField(&line.fields, "D", variable.Type, "++D")
	}
	setSLWDField(&line.fields, "N", variable.Name, "N")
	if variable.InitialValue != "" {
		setSLWDField(&line.fields, "IV", variable.InitialValue, "IV")
	}
	if variable.Group != "" {
		setSLWDField(&line.fields, "G", variable.Group, "G")
	}
	if variable.Comment != "" {
		setSLWDField(&line.fields, "Com", variable.Comment, "Com")
	}
	for _, key := range variable.ClearFields {
		if key == "D" || key == "N" {
			return fmt.Errorf("cannot clear required SLWD field %q", key)
		}
		removeSLWDFields(&line.fields, key)
	}
	for key, value := range variable.Attributes {
		setSLWDField(&line.fields, key, value, key)
	}
	updated, err := slwdVariableFromFields(line.fields)
	if err != nil {
		return err
	}
	line.variable, line.modified = &updated, !slwdFieldsEqual(before, line.fields)
	return nil
}

func (d *SLWDDocument) RenameVariable(oldName, newName string) error {
	if newName == "" {
		return errors.New("new SLWD variable name is required")
	}
	index := d.findVariable(oldName)
	if index < 0 {
		return fmt.Errorf("SLWD variable %q not found", oldName)
	}
	if oldName != newName && d.findVariable(newName) >= 0 {
		return fmt.Errorf("SLWD variable %q already exists", newName)
	}
	line := &d.lines[index]
	before := append([]slwdField(nil), line.fields...)
	setSLWDField(&line.fields, "N", newName, "N")
	updated, err := slwdVariableFromFields(line.fields)
	if err != nil {
		return err
	}
	line.variable, line.modified = &updated, !slwdFieldsEqual(before, line.fields)
	return nil
}

func (d *SLWDDocument) DeleteVariable(name string) error {
	index := d.findVariable(name)
	if index < 0 {
		return fmt.Errorf("SLWD variable %q not found", name)
	}
	d.lines[index].deleted = true
	return nil
}

func MarshalSLWDDocument(document SLWDDocument) ([]byte, error) {
	var output strings.Builder
	for _, line := range document.lines {
		if line.deleted {
			continue
		}
		if line.variable != nil && line.modified {
			output.WriteString(formatSLWDVariable(line.fields, line.native))
		} else {
			output.WriteString(line.raw)
		}
		output.WriteString(line.ending)
	}
	return []byte(output.String()), nil
}

func (d *SLWDDocument) findVariable(name string) int {
	for index, line := range d.lines {
		if !line.deleted && line.variable != nil && line.variable.Name == name {
			return index
		}
	}
	return -1
}

func parseSLWDVariableLine(raw string) (SLWDVariable, []slwdField, bool, error) {
	trimmed := strings.TrimSpace(raw)
	native := strings.Contains(trimmed, "\t")
	var tokens []string
	var err error
	if native {
		tokens = strings.Split(trimmed, "\t")
	} else {
		tokens, err = tokenizeSLWDFields(trimmed)
		if err != nil {
			return SLWDVariable{}, nil, false, fmt.Errorf("invalid SLWD variable line %q: %w", raw, err)
		}
	}
	fields := make([]slwdField, 0, len(tokens))
	for _, token := range tokens {
		if native {
			token = strings.TrimLeft(token, " \t")
		}
		key, value, ok := strings.Cut(token, "=")
		fields = append(fields, slwdField{key: key, value: value, hasEquals: ok})
	}
	variable, err := slwdVariableFromFields(fields)
	if err != nil {
		return SLWDVariable{}, nil, false, fmt.Errorf("invalid SLWD variable line %q", raw)
	}
	return variable, fields, native, nil
}

func slwdVariableFromFields(fields []slwdField) (SLWDVariable, error) {
	var variable SLWDVariable
	for _, field := range fields {
		if !field.hasEquals {
			continue
		}
		switch normalizeSLWDKey(field.key) {
		case "D":
			variable.Type = field.value
		case "N":
			variable.Name = field.value
		case "IV":
			variable.InitialValue = field.value
		case "G":
			variable.Group = field.value
		case "Com":
			variable.Comment = field.value
		default:
			if variable.Attributes == nil {
				variable.Attributes = make(map[string]string)
			}
			variable.Attributes[normalizeSLWDKey(field.key)] = field.value
		}
	}
	if variable.Name == "" || variable.Type == "" {
		return SLWDVariable{}, errors.New("SLWD variable name and type are required")
	}
	return variable, nil
}

func normalizeSLWDKey(key string) string { return strings.TrimLeft(key, "+") }
func setSLWDField(fields *[]slwdField, key, value, newKey string) {
	for index := range *fields {
		if (*fields)[index].hasEquals && normalizeSLWDKey((*fields)[index].key) == key {
			(*fields)[index].value = value
			return
		}
	}
	*fields = append(*fields, slwdField{key: newKey, value: value, hasEquals: true})
}
func removeSLWDFields(fields *[]slwdField, key string) {
	filtered := (*fields)[:0]
	for _, field := range *fields {
		if field.hasEquals && normalizeSLWDKey(field.key) == key {
			continue
		}
		filtered = append(filtered, field)
	}
	*fields = filtered
}
func slwdFieldsEqual(left, right []slwdField) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
func appendOptionalField(fields *[]slwdField, key, value string) {
	if value != "" {
		*fields = append(*fields, slwdField{key: key, value: value, hasEquals: true})
	}
}
func appendAttributeFields(fields *[]slwdField, attributes map[string]string) {
	keys := make([]string, 0, len(attributes))
	for key := range attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		*fields = append(*fields, slwdField{key: key, value: attributes[key], hasEquals: true})
	}
}
func cloneSLWDVariable(variable SLWDVariable) *SLWDVariable {
	copy := variable
	if variable.Attributes != nil {
		copy.Attributes = make(map[string]string, len(variable.Attributes))
		for key, value := range variable.Attributes {
			copy.Attributes[key] = value
		}
	}
	copy.ClearFields = append([]string(nil), variable.ClearFields...)
	return &copy
}

func formatSLWDVariable(fields []slwdField, native bool) string {
	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		if !field.hasEquals {
			parts = append(parts, field.key)
			continue
		}
		value := field.value
		if !native {
			value = formatSLWDValue(value)
		}
		parts = append(parts, field.key+"="+value)
	}
	separator := " "
	if native {
		separator = "\t"
	}
	return strings.Join(parts, separator)
}
func tokenizeSLWDFields(raw string) ([]string, error) {
	var fields []string
	var current strings.Builder
	inQuotes, escaped := false, false
	for _, r := range raw {
		if escaped {
			if r != '\\' && r != '"' {
				return nil, fmt.Errorf("unsupported escape \\%c", r)
			}
			current.WriteRune(r)
			escaped = false
			continue
		}
		if inQuotes && r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && (r == ' ' || r == '\t' || r == '\r' || r == '\n') {
			if current.Len() > 0 {
				fields = append(fields, current.String())
				current.Reset()
			}
			continue
		}
		current.WriteRune(r)
	}
	if escaped {
		return nil, errors.New("dangling escape")
	}
	if inQuotes {
		return nil, errors.New("unterminated quote")
	}
	if current.Len() > 0 {
		fields = append(fields, current.String())
	}
	return fields, nil
}
func formatSLWDValue(value string) string {
	if !strings.ContainsAny(value, " \t\r\n\\\"") {
		return value
	}
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + value + "\""
}

func WriteSLWDAtomic(path string, document SLWDDocument, protectedRoot string) error {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve SLWD path: %w", err)
	}
	if protectedRoot != "" {
		protected, err := filepath.Abs(protectedRoot)
		if err != nil {
			return fmt.Errorf("resolve protected root: %w", err)
		}
		if isWithin(protected, resolved) {
			return errors.New("refusing write inside protected Sysmac project root")
		}
	}
	original, err := os.ReadFile(resolved)
	if err != nil {
		return fmt.Errorf("read SLWD before write: %w", err)
	}
	updated, err := MarshalSLWDDocument(document)
	if err != nil {
		return err
	}
	backup := resolved + ".backup"
	if err := rotateBackup(resolved); err != nil {
		return fmt.Errorf("rotate SLWD backup: %w", err)
	}
	if err := os.WriteFile(backup, original, 0600); err != nil {
		return fmt.Errorf("write SLWD backup: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".sysmac-slwd-*.tmp")
	if err != nil {
		return fmt.Errorf("create SLWD temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(updated); err != nil {
		tmp.Close()
		return fmt.Errorf("write SLWD temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flush SLWD temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close SLWD temporary file: %w", err)
	}
	if err := os.Rename(tmpPath, resolved); err != nil {
		return fmt.Errorf("replace SLWD atomically: %w", err)
	}
	return nil
}

