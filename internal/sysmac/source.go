package sysmac

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
)

type structuredTextModel struct {
	Text string `xml:"Text"`
}

type SLWDVariable struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	InitialValue string            `json:"initialValue,omitempty"`
	Group        string            `json:"group,omitempty"`
	Comment      string            `json:"comment,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
	ClearFields  []string          `json:"clearFields,omitempty"`
}

func ReadStructuredText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read Structured Text: %w", err)
	}
	modelText, err := directStructuredTextValue(data)
	if err != nil {
		return "", fmt.Errorf("parse Structured Text: %w", err)
	}
	// Sysmac stores CR as an XML character reference and LF as the literal
	// line separator. Normalize the decoded text to Windows line endings.
	text := strings.ReplaceAll(modelText, "\r\n", "\n")
	return strings.ReplaceAll(text, "\n", "\r\n"), nil
}

func directStructuredTextValue(data []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	depth, textDepth, count := 0, 0, 0
	var text strings.Builder
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 && value.Name.Local == "Text" {
				count++
				textDepth = depth + 1
			}
			depth++
		case xml.CharData:
			if textDepth > 0 && depth == textDepth {
				text.Write([]byte(value))
			}
		case xml.EndElement:
			if textDepth > 0 && depth == textDepth {
				textDepth = 0
			}
			depth--
		}
	}
	if count == 0 {
		return "", fmt.Errorf("Structured Text XML has no direct Text element")
	}
	if count > 1 {
		return "", fmt.Errorf("Structured Text XML has multiple direct Text elements")
	}
	return text.String(), nil
}

// ReadStructuredTextEntity resolves a Structured Text POU body by entity ID and reads its source.
func ReadStructuredTextEntity(projectRoot, entityID string) (string, error) {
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
	payload, err := findEntityPayload(projectRoot, entityID)
	if err != nil {
		return "", err
	}
	return ReadStructuredText(payload)
}

func ReadSLWDVariables(path string) ([]SLWDVariable, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read SLWD variables: %w", err)
	}
	document, err := ParseSLWDDocument(data)
	if err != nil {
		return nil, fmt.Errorf("parse SLWD variables: %w", err)
	}
	return document.Variables(), nil
}

