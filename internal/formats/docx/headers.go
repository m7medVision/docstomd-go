package docx

import (
	"log/slog"

	"github.com/m7medVision/docstomd-go/internal/model"
	"github.com/m7medVision/docstomd-go/internal/opc"
)

// refSet is one section's header or footer relationship ids. An empty id
// means that type is not set. An omitted reference keeps the previous
// section's id: first is emitted only when the section has titlePg, even
// only when the document has evenAndOddHeaders.
type refSet struct {
	first string
	def   string
	even  string
}

func (c *converter) marginals(body *opc.Element) (headers, footers [][]model.Block, err error) {
	evenOdd, err := c.evenAndOddHeaders()
	if err != nil {
		return nil, nil, err
	}
	var prevH, prevF refSet
	cache := map[string][]model.Block{}
	for _, sect := range collectSections(body) {
		prevH = applyRefs(prevH, sect, "headerReference")
		prevF = applyRefs(prevF, sect, "footerReference")
		title, _ := onOff(sect, "titlePg")
		headers, err = c.appendMarginal(headers, prevH, title, evenOdd, "hdr", cache)
		if err != nil {
			return nil, nil, err
		}
		footers, err = c.appendMarginal(footers, prevF, title, evenOdd, "ftr", cache)
		if err != nil {
			return nil, nil, err
		}
	}
	return headers, footers, nil
}

func (c *converter) evenAndOddHeaders() (bool, error) {
	root, err := c.pkg.OptionalXML(c.rels.PartOfType(opc.RelSettings, "settings.xml"))
	if err != nil || root == nil || !root.Is(nsW, "settings") {
		return false, err
	}
	on, _ := onOff(root, "evenAndOddHeaders")
	return on, nil
}

func collectSections(parent *opc.Element) []*opc.Element {
	var out []*opc.Element
	var walk func(*opc.Element)
	walk = func(parent *opc.Element) {
		if parent == nil {
			return
		}
		for e := range parent.Elements() {
			switch {
			case e.Is(nsMC, "AlternateContent"):
				if branch := alternateBranch(e); branch != nil {
					walk(branch)
				}
			case e.Is(nsW, "sdt"):
				walk(child(e, "sdtContent"))
			case e.Is(nsW, "customXml"):
				walk(e)
			case e.Is(nsW, "p"):
				if sect := child(child(e, "pPr"), "sectPr"); sect != nil {
					out = append(out, sect)
				}
			case e.Is(nsW, "sectPr"):
				out = append(out, e)
			}
		}
	}
	walk(parent)
	return out
}

func applyRefs(prev refSet, sect *opc.Element, local string) refSet {
	next := prev
	for ref := range sect.Children(nsW, local) {
		id, ok := ref.QualifiedAttr(nsR, "id")
		if !ok || id == "" {
			continue
		}
		switch typ, _ := ref.Attr(nsW, "type"); typ {
		case "first":
			next.first = id
		case "even":
			next.even = id
		default:
			next.def = id
		}
	}
	return next
}

func (c *converter) appendMarginal(dst [][]model.Block, refs refSet, title, evenOdd bool, root string, cache map[string][]model.Block) ([][]model.Block, error) {
	ids := make([]string, 0, 3)
	if title {
		ids = append(ids, refs.first)
	}
	ids = append(ids, refs.def)
	if evenOdd {
		ids = append(ids, refs.even)
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		blocks, err := c.marginalPart(id, root, cache)
		if err != nil {
			return nil, err
		}
		if model.EmptyBlocks(blocks) {
			continue
		}
		dst = append(dst, blocks)
	}
	return dst, nil
}

func (c *converter) marginalPart(id, rootLocal string, cache map[string][]model.Block) ([]model.Block, error) {
	rel, ok := c.rels.ByID(id)
	if !ok || rel.External {
		return nil, nil
	}
	want := opc.RelHeader
	if rootLocal == "ftr" {
		want = opc.RelFooter
	}
	if rel.Type != want {
		return nil, nil
	}
	path, ok := c.rels.PartPath(id)
	if !ok {
		return nil, nil
	}
	if blocks, ok := cache[path]; ok {
		return blocks, nil
	}
	root, err := c.pkg.OptionalXML(path)
	if err != nil {
		return nil, err
	}
	if root == nil {
		slog.Warn("relationship target is missing", "part", path)
		cache[path] = nil
		return nil, nil
	}
	if !root.Is(nsW, rootLocal) {
		cache[path] = nil
		return nil, nil
	}
	rels, err := c.pkg.Rels(path)
	if err != nil {
		return nil, err
	}
	hc := *c
	hc.rels = rels
	hc.counters = map[int]*counterState{}
	blocks, err := hc.parseBlocks(root)
	if err != nil {
		return nil, err
	}
	cache[path] = blocks
	return blocks, nil
}
