package sysmac

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func WriteStructuredTextEntity(projectRoot, entityID, text, protectedRoot string) error {
	payload, err := StructuredTextEntityPayloadPath(projectRoot, entityID)
	if err != nil {
		return err
	}
	return WriteStructuredTextAtomic(payload, text, protectedRoot)
}

// StructuredTextEntityPayloadPath resolves a supported Structured Text body payload.
func StructuredTextEntityPayloadPath(projectRoot, entityID string) (string, error) {
	project, err := loadOEMProject(projectRoot)
	if err != nil {
		return "", err
	}
	entity, ok := project.EntitiesByID[entityID]
	if !ok {
		return "", fmt.Errorf("Sysmac entity %q not found", entityID)
	}
	if entity.Type != "PouBody" || entity.Subtype != "StructuredText" {
		return "", fmt.Errorf("Sysmac entity %q is %s/%s, not a Structured Text body", entityID, entity.Type, entity.Subtype)
	}
	return findEntityPayload(projectRoot, entityID)
}

// EntityPayloadPath resolves the XML payload for any indexed native entity.
func EntityPayloadPath(projectRoot, entityID string) (string, error) {
	project, err := loadOEMProject(projectRoot)
	if err != nil {
		return "", err
	}
	if _, ok := project.EntitiesByID[entityID]; !ok {
		return "", fmt.Errorf("Sysmac entity %q not found", entityID)
	}
	return findEntityPayload(projectRoot, entityID)
}

func ReadEntityPayload(projectRoot, entityID string) ([]byte, string, error) {
	path, err := EntityPayloadPath(projectRoot, entityID)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read entity payload: %w", err)
	}
	return data, path, nil
}

func WriteEntityPayloadAtomic(projectRoot, entityID string, data []byte, protectedRoot string) (string, error) {
	path, err := EntityPayloadPath(projectRoot, entityID)
	if err != nil {
		return "", err
	}
	newRoot, err := validateNativeXML(data)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if protectedRoot != "" {
		protected, err := filepath.Abs(protectedRoot)
		if err != nil {
			return "", err
		}
		if isWithin(protected, resolved) {
			return "", errors.New("refusing write inside protected Sysmac project root")
		}
	}
	original, err := os.ReadFile(resolved)
	if err != nil {
		return "", err
	}
	originalRoot, err := validateNativeXML(original)
	if err != nil {
		return "", fmt.Errorf("existing entity payload is invalid XML: %w", err)
	}
	if newRoot != originalRoot {
		return "", fmt.Errorf("entity payload root %q does not match existing root %q", formatXMLName(newRoot), formatXMLName(originalRoot))
	}
	backup := resolved + ".backup"
	if err := rotateBackup(resolved); err != nil {
		return "", err
	}
	if err := os.WriteFile(backup, original, 0600); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".sysmac-payload-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, resolved); err != nil {
		return "", err
	}
	return backup, nil
}

func validateNativeXML(data []byte) (xml.Name, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	depth, roots := 0, 0
	var root xml.Name
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return xml.Name{}, errors.New("entity payload is not valid XML")
		}
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots > 1 {
					return xml.Name{}, errors.New("entity payload must contain exactly one root element")
				}
				root = value.Name
			}
			depth++
		case xml.EndElement:
			depth--
			if depth < 0 {
				return xml.Name{}, errors.New("entity payload has invalid XML nesting")
			}
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(value)) != "" {
				return xml.Name{}, errors.New("entity payload has text outside its root element")
			}
		}
	}
	if depth != 0 {
		return xml.Name{}, errors.New("entity payload has unclosed XML elements")
	}
	if roots != 1 || root.Local == "" {
		return xml.Name{}, errors.New("entity payload must contain exactly one root element")
	}
	return root, nil
}

func formatXMLName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}
	return "{" + name.Space + "}" + name.Local
}

func loadOEMProject(root string) (OEMProject, error) {
	oem, err := findOEM(root)
	if err != nil {
		return OEMProject{}, err
	}
	return ParseOEM(oem)
}

func findEntityPayload(root, entityID string) (string, error) {
	var matches []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".xml") {
			return nil
		}
		base := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		if strings.EqualFold(base, entityID) {
			matches = append(matches, path)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("find entity payload: %w", err)
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("no payload file found for Sysmac entity %q", entityID)
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("multiple payload files found for Sysmac entity %q", entityID)
	}
	return matches[0], nil
}

func WriteStructuredTextAtomic(path, text, protectedRoot string) error {
	resolvedPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve source path: %w", err)
	}
	if protectedRoot != "" {
		protectedPath, err := filepath.Abs(protectedRoot)
		if err != nil {
			return fmt.Errorf("resolve protected root: %w", err)
		}
		if isWithin(protectedPath, resolvedPath) {
			return errors.New("refusing write inside protected Sysmac project root")
		}
	}

	original, err := os.ReadFile(resolvedPath)
	if err != nil {
		return fmt.Errorf("read source before write: %w", err)
	}
	updated, err := replaceStructuredTextDocument(original, text)
	if err != nil {
		return fmt.Errorf("patch Structured Text: %w", err)
	}

	backupPath := resolvedPath + ".backup"
	if err := rotateBackup(resolvedPath); err != nil {
		return fmt.Errorf("rotate source backup: %w", err)
	}
	if err := os.WriteFile(backupPath, original, 0600); err != nil {
		return fmt.Errorf("write source backup: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolvedPath), ".sysmac-write-*.tmp")
	if err != nil {
		return fmt.Errorf("create atomic write file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return fmt.Errorf("set temporary file permissions: %w", err)
	}
	if _, err := tmp.Write(updated); err != nil {
		tmp.Close()
		return fmt.Errorf("write temporary source: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("flush temporary source: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary source: %w", err)
	}
	if err := os.Rename(tmpPath, resolvedPath); err != nil {
		return fmt.Errorf("replace source atomically: %w", err)
	}
	return nil
}

func replaceStructuredTextDocument(original []byte, text string) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(original))
	depth := 0
	textStart, textEnd := -1, -1
	textElementStart, textElementName := -1, ""

	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse XML: %w", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 && value.Name.Local == "Text" && textStart < 0 {
				textStart = int(decoder.InputOffset())
				textElementStart = bytes.LastIndex(original[:textStart], []byte("<"))
				textElementName = rawElementName(original[textElementStart:textStart])
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 1 && value.Name.Local == "Text" && textStart >= 0 && textEnd < 0 {
				end := int(decoder.InputOffset())
				opening := original[textElementStart:textStart]
				if bytes.HasSuffix(bytes.TrimSpace(opening), []byte("/>")) {
					textEnd = end
				} else {
					textEnd = bytes.LastIndex(original[textStart:end], []byte("<")) + textStart
				}
			}
		}
	}
	if textStart < 0 {
		return nil, errors.New("Structured Text XML has no direct Text element")
	}
	if textEnd < 0 {
		return nil, errors.New("Structured Text XML has no complete Text element")
	}

	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(text)); err != nil {
		return nil, fmt.Errorf("escape source text: %w", err)
	}
	if bytes.HasSuffix(bytes.TrimSpace(original[textElementStart:textStart]), []byte("/>")) {
		opening := append([]byte(nil), original[textElementStart:textStart]...)
		openingEnd := bytes.LastIndex(opening, []byte("/>"))
		opening = append(opening[:openingEnd], '>')
		closing := []byte("</" + textElementName + ">")
		updated := make([]byte, 0, len(original)+escaped.Len()+len(closing))
		updated = append(updated, original[:textElementStart]...)
		updated = append(updated, opening...)
		updated = append(updated, escaped.Bytes()...)
		updated = append(updated, closing...)
		updated = append(updated, original[textEnd:]...)
		return updated, nil
	}

	updated := make([]byte, 0, len(original)+escaped.Len()-textEnd+textStart)
	updated = append(updated, original[:textStart]...)
	updated = append(updated, escaped.Bytes()...)
	updated = append(updated, original[textEnd:]...)
	return updated, nil
}

func rawElementName(opening []byte) string {
	start := bytes.IndexByte(opening, '<') + 1
	end := start
	for end < len(opening) && opening[end] != ' ' && opening[end] != '\t' && opening[end] != '/' && opening[end] != '>' {
		end++
	}
	return string(opening[start:end])
}

func isWithin(root, path string) bool {
	root = strings.TrimRight(filepath.Clean(root), string(filepath.Separator)) + string(filepath.Separator)
	path = strings.TrimRight(filepath.Clean(path), string(filepath.Separator)) + string(filepath.Separator)
	return strings.HasPrefix(strings.ToLower(path), strings.ToLower(root))
}

