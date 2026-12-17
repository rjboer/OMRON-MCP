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

type oemNode struct {
	Name     xml.Name
	Attrs    []xml.Attr
	Text     string
	Children []*oemNode
	Content  []oemContent
	Leading  []xml.Token
	Trailing []xml.Token
}

type oemContent struct {
	node  *oemNode
	token xml.Token
}

func loadOEMDocument(path string) (*oemNode, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read OEM document: %w", err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var root *oemNode
	stack := []*oemNode{}
	rootClosed := false
	var leading []xml.Token
	for {
		token, err := decoder.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("parse OEM document: %w", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			node := &oemNode{Name: value.Name, Attrs: append([]xml.Attr(nil), value.Attr...)}
			if len(stack) == 0 {
				if root != nil || rootClosed {
					return nil, errors.New("OEM document has multiple root elements")
				}
				root = node
			} else {
				stack[len(stack)-1].Children = append(stack[len(stack)-1].Children, node)
				stack[len(stack)-1].Content = append(stack[len(stack)-1].Content, oemContent{node: node})
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("invalid OEM XML nesting")
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				rootClosed = true
			}
		case xml.CharData:
			if len(stack) > 0 {
				node := stack[len(stack)-1]
				node.Text += string(value)
				node.Content = append(node.Content, oemContent{token: append(xml.CharData(nil), value...)})
			} else if root != nil {
				if strings.TrimSpace(string(value)) != "" {
					return nil, errors.New("OEM document has non-whitespace content outside the root")
				}
				root.Trailing = append(root.Trailing, xml.CharData(append([]byte(nil), value...)))
			}
		case xml.Comment:
			if len(stack) > 0 {
				stack[len(stack)-1].Content = append(stack[len(stack)-1].Content, oemContent{token: append(xml.Comment(nil), value...)})
			} else if root == nil {
				leading = append(leading, append(xml.Comment(nil), value...))
			} else {
				root.Trailing = append(root.Trailing, append(xml.Comment(nil), value...))
			}
		case xml.ProcInst:
			copyToken := xml.ProcInst{Target: value.Target, Inst: append([]byte(nil), value.Inst...)}
			if len(stack) > 0 {
				stack[len(stack)-1].Content = append(stack[len(stack)-1].Content, oemContent{token: copyToken})
			} else if root == nil {
				leading = append(leading, copyToken)
			} else {
				root.Trailing = append(root.Trailing, copyToken)
			}
		case xml.Directive:
			copyToken := xml.Directive(append([]byte(nil), value...))
			if len(stack) > 0 {
				stack[len(stack)-1].Content = append(stack[len(stack)-1].Content, oemContent{token: copyToken})
			} else if root == nil {
				leading = append(leading, copyToken)
			} else {
				root.Trailing = append(root.Trailing, copyToken)
			}
		}
	}
	if len(stack) != 0 {
		return nil, errors.New("OEM document has unclosed elements")
	}
	if root == nil || root.Name.Local == "" {
		return nil, errors.New("OEM document is empty")
	}
	root.Leading = leading
	return root, nil
}

func saveOEMDocument(path string, root *oemNode, protectedRoot string) error {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if protectedRoot != "" {
		protected, err := filepath.Abs(protectedRoot)
		if err != nil {
			return err
		}
		if isWithin(protected, resolved) {
			return errors.New("refusing write inside protected Sysmac project root")
		}
	}
	original, err := os.ReadFile(resolved)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".sysmac-oem-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	encoder := xml.NewEncoder(tmp)
	for _, token := range root.Leading {
		if err := encoder.EncodeToken(token); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := encoder.Encode(root); err != nil {
		tmp.Close()
		return err
	}
	if err := encoder.Flush(); err != nil {
		tmp.Close()
		return err
	}
	for _, token := range root.Trailing {
		if err := encoder.EncodeToken(token); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := encoder.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := rotateBackup(resolved); err != nil {
		return err
	}
	if err := os.WriteFile(resolved+".backup", original, 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, resolved)
}

// MarshalXML emits the native element instead of serializing the Go model
// fields (Name, Attrs, Children) as XML elements. Content is kept in source
// order so comments, processing instructions and mixed text remain attached
// to their original location.
func (node oemNode) MarshalXML(encoder *xml.Encoder, _ xml.StartElement) error {
	start := xml.StartElement{Name: node.Name, Attr: node.Attrs}
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	if len(node.Content) == 0 {
		if node.Text != "" {
			if err := encoder.EncodeToken(xml.CharData(node.Text)); err != nil {
				return err
			}
		}
		for _, child := range node.Children {
			if err := encoder.Encode(child); err != nil {
				return err
			}
		}
	} else {
		for _, item := range node.Content {
			if item.node != nil {
				if err := encoder.Encode(item.node); err != nil {
					return err
				}
				continue
			}
			if item.token != nil {
				if err := encoder.EncodeToken(item.token); err != nil {
					return err
				}
			}
		}
	}
	return encoder.EncodeToken(start.End())
}

func attr(node *oemNode, name string) string {
	for _, item := range node.Attrs {
		if item.Name.Local == name {
			return item.Value
		}
	}
	return ""
}

func setAttr(node *oemNode, name, value string) {
	for index := range node.Attrs {
		if node.Attrs[index].Name.Local == name {
			node.Attrs[index].Value = value
			return
		}
	}
	node.Attrs = append(node.Attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

func entityNode(node *oemNode) bool { return node.Name.Local == "Entity" }

func findNode(node *oemNode, id string) *oemNode {
	if entityNode(node) && attr(node, "id") == id {
		return node
	}
	for _, child := range node.Children {
		if found := findNode(child, id); found != nil {
			return found
		}
	}
	return nil
}

func findParent(node *oemNode, id string) (*oemNode, *oemNode) {
	for _, child := range node.Children {
		if child.Name.Local == "ChildEntities" {
			for _, entity := range child.Children {
				if entityNode(entity) && attr(entity, "id") == id {
					return node, entity
				}
			}
		}
		if parent, found := findParent(child, id); found != nil {
			return parent, found
		}
	}
	return nil, nil
}

func findChildEntities(node *oemNode, create bool) *oemNode {
	for _, child := range node.Children {
		if child.Name.Local == "ChildEntities" {
			return child
		}
	}
	if !create {
		return nil
	}
	child := &oemNode{Name: xml.Name{Local: "ChildEntities"}}
	node.Children = append(node.Children, child)
	return child
}

func appendEntity(parent *oemNode, entity *oemNode) {
	children := findChildEntities(parent, true)
	children.Children = append(children.Children, entity)
	insertAt := len(children.Content)
	for index := len(children.Content) - 1; index >= 0; index-- {
		if char, ok := children.Content[index].token.(xml.CharData); ok && strings.TrimSpace(string(char)) == "" {
			insertAt = index
			continue
		}
		break
	}
	children.Content = append(children.Content, oemContent{})
	copy(children.Content[insertAt+1:], children.Content[insertAt:])
	children.Content[insertAt] = oemContent{node: entity}
}

func removeNode(parent, target *oemNode) bool {
	children := findChildEntities(parent, false)
	if children == nil {
		return false
	}
	for index, child := range children.Children {
		if child == target {
			children.Children = append(children.Children[:index], children.Children[index+1:]...)
			for contentIndex, content := range children.Content {
				if content.node == target {
					children.Content = append(children.Content[:contentIndex], children.Content[contentIndex+1:]...)
					break
				}
			}
			return true
		}
	}
	return false
}

func cloneNode(node *oemNode) *oemNode {
	clone := &oemNode{Name: node.Name, Attrs: append([]xml.Attr(nil), node.Attrs...), Text: node.Text}
	children := make(map[*oemNode]*oemNode, len(node.Children))
	for _, child := range node.Children {
		copied := cloneNode(child)
		children[child] = copied
		clone.Children = append(clone.Children, copied)
	}
	for _, item := range node.Content {
		if item.node != nil {
			clone.Content = append(clone.Content, oemContent{node: children[item.node]})
			continue
		}
		clone.Content = append(clone.Content, oemContent{token: cloneXMLToken(item.token)})
	}
	return clone
}

func cloneXMLToken(token xml.Token) xml.Token {
	switch value := token.(type) {
	case xml.CharData:
		return xml.CharData(append([]byte(nil), value...))
	case xml.Comment:
		return xml.Comment(append([]byte(nil), value...))
	case xml.Directive:
		return xml.Directive(append([]byte(nil), value...))
	case xml.ProcInst:
		return xml.ProcInst{Target: value.Target, Inst: append([]byte(nil), value.Inst...)}
	default:
		return token
	}
}

type OEMMutation struct {
	Operation string
	EntityID  string
	ParentID  string
	Name      string
	Type      string
	Subtype   string
}

func ApplyOEMMutation(path string, mutation OEMMutation, protectedRoot string) (string, error) {
	root, err := loadOEMDocument(path)
	if err != nil {
		return "", err
	}
	entity := findNode(root, mutation.EntityID)
	var changedID = mutation.EntityID
	var cloneIDMap map[string]string
	switch mutation.Operation {
	case "rename":
		if entity == nil {
			return "", fmt.Errorf("OEM entity %q not found", mutation.EntityID)
		}
		if mutation.Name == "" {
			return "", errors.New("entity name is required")
		}
		setAttr(entity, "name", mutation.Name)
	case "create":
		parent := findNode(root, mutation.ParentID)
		if parent == nil {
			return "", fmt.Errorf("parent entity %q not found", mutation.ParentID)
		}
		if mutation.Name == "" || mutation.Type == "" {
			return "", errors.New("entity name and type are required")
		}
		if findNode(root, mutation.EntityID) != nil {
			return "", fmt.Errorf("entity %q already exists", mutation.EntityID)
		}
		created := &oemNode{Name: xml.Name{Local: "Entity"}, Attrs: []xml.Attr{
			{Name: xml.Name{Local: "type"}, Value: mutation.Type},
			{Name: xml.Name{Local: "subtype"}, Value: mutation.Subtype},
			{Name: xml.Name{Local: "name"}, Value: mutation.Name},
			{Name: xml.Name{Local: "id"}, Value: mutation.EntityID},
			{Name: xml.Name{Local: "trackingId"}, Value: newEntityID()},
		}}
		appendEntity(parent, created)
	case "move":
		if entity == nil {
			return "", fmt.Errorf("OEM entity %q not found", mutation.EntityID)
		}
		parent := findNode(root, mutation.ParentID)
		if parent == nil {
			return "", fmt.Errorf("parent entity %q not found", mutation.ParentID)
		}
		oldParent, _ := findParent(root, mutation.EntityID)
		if oldParent == nil || entity == root || entity == parent || containsNode(entity, parent) {
			return "", errors.New("invalid OEM move hierarchy")
		}
		if oldParent != parent {
			if !removeNode(oldParent, entity) {
				return "", errors.New("OEM entity is not removable from its current parent")
			}
			appendEntity(parent, entity)
		}
	case "clone":
		if entity == nil {
			return "", fmt.Errorf("OEM entity %q not found", mutation.EntityID)
		}
		parent := findNode(root, mutation.ParentID)
		if parent == nil {
			return "", fmt.Errorf("parent entity %q not found", mutation.ParentID)
		}
		clone := cloneNode(entity)
		cloneIDMap = map[string]string{}
		resetCloneIDs(clone, cloneIDMap)
		if mutation.Name != "" {
			setAttr(clone, "name", mutation.Name)
		}
		changedID = attr(clone, "id")
		appendEntity(parent, clone)
	case "delete":
		if entity == nil {
			return "", fmt.Errorf("OEM entity %q not found", mutation.EntityID)
		}
		parent, _ := findParent(root, mutation.EntityID)
		if parent == nil {
			return "", errors.New("OEM solution root cannot be deleted")
		}
		if !removeNode(parent, entity) {
			return "", errors.New("OEM entity is not removable from its parent")
		}
	default:
		return "", fmt.Errorf("unsupported OEM mutation %q", mutation.Operation)
	}
	if err := saveOEMDocument(path, root, protectedRoot); err != nil {
		return "", err
	}
	if mutation.Operation == "clone" {
		copied, err := cloneEntityPayloadFiles(filepath.Dir(path), cloneIDMap)
		if err != nil {
			if original, readErr := os.ReadFile(path + ".backup"); readErr == nil {
				_ = os.WriteFile(path, original, 0600)
			}
			for _, copiedPath := range copied {
				_ = os.Remove(copiedPath)
			}
			return "", fmt.Errorf("clone entity payloads: %w", err)
		}
	}
	return changedID, nil
}

func containsNode(root, target *oemNode) bool {
	for _, child := range root.Children {
		if child == target || containsNode(child, target) {
			return true
		}
	}
	return false
}

func resetCloneIDs(node *oemNode, idMap map[string]string) {
	if entityNode(node) {
		oldID := attr(node, "id")
		newID := newEntityID()
		idMap[oldID] = newID
		setAttr(node, "id", newID)
		setAttr(node, "trackingId", newEntityID())
	}
	for _, child := range node.Children {
		resetCloneIDs(child, idMap)
	}
}

func cloneEntityPayloadFiles(root string, idMap map[string]string) ([]string, error) {
	var copied []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || strings.HasSuffix(strings.ToLower(entry.Name()), ".backup") {
			return nil
		}
		base := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		newID, ok := idMap[base]
		if !ok || strings.EqualFold(filepath.Ext(entry.Name()), ".oem") {
			return nil
		}
		target := filepath.Join(filepath.Dir(path), newID+filepath.Ext(entry.Name()))
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("payload target %q already exists", target)
		} else if !os.IsNotExist(err) {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
			return err
		}
		copied = append(copied, target)
		return nil
	})
	return copied, err
}

