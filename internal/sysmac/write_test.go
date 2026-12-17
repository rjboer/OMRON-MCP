package sysmac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteStructuredTextAtomicCreatesBackup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "body.xml")
	original := `<StructuredTextModel xmlns="http://schemas.datacontract.org/2004/07/Omron.Cxap.Modules.StructuredText.Core"><Text>Old</Text></StructuredTextModel>`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	if err := WriteStructuredTextAtomic(path, "New\r\nLine", filepath.Join(root, "protected")); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".backup")
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != original {
		t.Fatalf("backup = %q, want original", backup)
	}
	got, err := ReadStructuredText(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != "New\r\nLine" {
		t.Fatalf("source = %q", got)
	}
}

func TestWriteStructuredTextAtomicPreservesSysmacNamespace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "body.xml")
	original := `<StructuredTextModel xmlns="http://schemas.datacontract.org/2004/07/Omron.Cxap.Modules.StructuredText.Core"><Text>Old</Text></StructuredTextModel>`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteStructuredTextAtomic(path, "New", filepath.Join(root, "protected")); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), `xmlns="http://schemas.datacontract.org/2004/07/Omron.Cxap.Modules.StructuredText.Core"`) {
		t.Fatalf("updated XML lost Sysmac namespace: %s", updated)
	}
}

func TestWriteStructuredTextAtomicRejectsProtectedRoot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "body.xml")
	if err := os.WriteFile(path, []byte(`<StructuredTextModel><Text>Old</Text></StructuredTextModel>`), 0600); err != nil {
		t.Fatal(err)
	}

	err := WriteStructuredTextAtomic(path, "New", root)
	if err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("error = %v, want protected-root error", err)
	}
}

func TestWriteStructuredTextAtomicPreservesUnknownXMLContent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "body.xml")
	original := `<?xml version="1.0"?><StructuredTextModel xmlns="urn:test" extra="keep"><Meta x="1">meta</Meta><!--keep--><Text>Old</Text></StructuredTextModel>`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteStructuredTextAtomic(path, "New & <value>", filepath.Join(root, "protected")); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updated)
	for _, want := range []string{`xmlns="urn:test"`, `extra="keep"`, `<Meta x="1">meta</Meta>`, `<!--keep-->`, `New &amp; &lt;value&gt;`} {
		if !strings.Contains(text, want) {
			t.Fatalf("updated XML lost %q: %s", want, text)
		}
	}
}

func TestReadStructuredTextRejectsMissingTextElement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "body.xml")
	if err := os.WriteFile(path, []byte(`<StructuredTextModel><Metadata>Only metadata</Metadata></StructuredTextModel>`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStructuredText(path); err == nil || !strings.Contains(err.Error(), "no direct Text element") {
		t.Fatalf("ReadStructuredText error = %v, want missing Text error", err)
	}
}

func TestWriteEntityPayloadAtomicRejectsInvalidDocumentShape(t *testing.T) {
	root := t.TempDir()
	oem := `<sysmac><Entity type="Solution" name="Demo" id="root"/></sysmac>`
	if err := os.WriteFile(filepath.Join(root, "project.oem"), []byte(oem), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "root.xml")
	if err := os.WriteFile(path, []byte(`<Body/>`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteEntityPayloadAtomic(root, "root", []byte(`<Body/><Other/>`), ""); err == nil || !strings.Contains(err.Error(), "exactly one root") {
		t.Fatalf("multiple-root error = %v", err)
	}
	if _, err := WriteEntityPayloadAtomic(root, "root", []byte(`<Other/>`), ""); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("root-mismatch error = %v", err)
	}
}

