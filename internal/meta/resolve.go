package meta

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"pdf-watcher/internal/extract"
)

type Resolver struct {
	Crossref     *CrossrefClient
	PubMed       *PubMedClient
	Models       []*OpenAIClient
	OnModelError func(string, error)
}

type ResolveInput struct {
	Path, Text     string
	LayoutPage     func() string
	PDFPath        string // Original PDF to send if local identification is insufficient.
	Title, Subject string // PDF Info title and subject, when present
}

const NoMatch = "no catalogue record matched the document"

var (
	referenceHeading = regexp.MustCompile("(?im)(?:^|\\n)\\s*(?:[0-9.]+\\s*)?(?:references|bibliography|参考文献)\\s*[:：]?(?:\\s*$|\\s*\\[?1[.\\]])")
	validPMID        = regexp.MustCompile("^[1-9][0-9]{0,8}$")
)

// titleKey tolerates PDF layout artifacts without stripping meaningful words like "supplement".
func titleKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func usefulTitle(s string) bool {
	n := utf8.RuneCountInString(titleKey(s))
	return n >= MinTitleNormLen && n <= 350
}

func frontMatter(text string) string {
	front := extract.FrontText(text, 3000)
	if start := referenceHeading.FindStringIndex(front); start != nil {
		front = front[:start[0]]
	}
	return strings.TrimSpace(front)
}

func (r *Resolver) ResolveFull(in ResolveInput) Record {
	front := frontMatter(in.Text)
	if front == "" && in.LayoutPage != nil {
		front = frontMatter(in.LayoutPage())
		in.LayoutPage = nil
	}
	title := strings.TrimSpace(in.Title)
	header := titleKey(front)
	ids := MergeIDs(ExtractIDs(in.Subject), ExtractIDs(front))
	ids = MergeIDs(ids, ExtractIDsFromPath(in.Path))
	supported := func(rec Record) bool {
		key := titleKey(rec.Title)
		if key == "" {
			return false
		}
		if key == titleKey(title) || (usefulTitle(rec.Title) && strings.Contains(header, key)) {
			return true
		}
		// A short title must match a whole title line.
		for _, line := range strings.Split(front, "\n") {
			if titleKey(line) == key {
				return true
			}
		}
		return false
	}
	hints, hasPage, aiErr := r.modelHints(in, front)
	if aiErr != nil {
		return reviewRecord(in.Path, "AI identification failed: "+aiErr.Error())
	}
	if hints == (searchHints{}) {
		return reviewRecord(in.Path, "AI did not identify this document")
	}
	modelSupports := func(rec Record) bool {
		if rec.Title == "" {
			return false
		}
		if usefulTitle(hints.Title) && titleKey(hints.Title) == titleKey(rec.Title) {
			return true
		}
		candidate := hints.identifiers(front, hasPage)
		return candidate != (IDs{}) && confirmsIDs(rec, candidate)
	}
	rec, err := r.lookupIDs(ids)
	if err != nil {
		return reviewRecord(in.Path, err.Error())
	}
	if supported(rec) && modelSupports(rec) {
		return rec
	}

	if in.LayoutPage != nil {
		if layout := frontMatter(in.LayoutPage()); layout != "" {
			front = layout
			header = titleKey(front)
			if supported(rec) && modelSupports(rec) {
				return rec
			}
			layoutIDs := MergeIDs(ExtractIDs(in.Subject), ExtractIDs(front))
			layoutIDs = MergeIDs(layoutIDs, ExtractIDsFromPath(in.Path))
			if layoutIDs != (IDs{}) && layoutIDs != ids {
				ids = layoutIDs
				hit, err := r.lookupIDs(ids)
				if err != nil {
					return reviewRecord(in.Path, err.Error())
				}
				rec = hit
				if supported(hit) && modelSupports(hit) {
					return hit
				}
			}
		}
	}
	// Only catalogue records corroborated by the document can become citations.
	var modelTitle string
	if hints != (searchHints{}) {
		visual := hasPage && usefulTitle(hints.Title) && strings.TrimSpace(hints.FirstAuthorLastName) != ""
		if usefulTitle(hints.Title) && strings.Contains(header, titleKey(hints.Title)) {
			modelTitle = hints.Title
		}
		candidate := hints.identifiers(front, visual)
		if candidate != (IDs{}) {
			candidate = MergeIDs(candidate, ids)
			hit := rec
			if candidate != ids {
				hit, err = r.lookupIDs(candidate)
			}
			if err != nil {
				return reviewRecord(in.Path, err.Error())
			}
			if confirmsIDs(hit, ids) && (supported(hit) || (visual && hints.matches(hit))) {
				hit.Source += "+ai-id"
				return hit
			}
		}
		if usefulTitle(hints.Title) && hints.FirstAuthorLastName != "" {
			hit, err := r.lookupTitle(hints.Title)
			if err != nil {
				return reviewRecord(in.Path, err.Error())
			}
			if hints.matches(hit) && confirmsIDs(hit, ids) && confirmsIDs(hit, candidate) {
				return hit
			}
		}
	}

	// Query only bounded title hints. Title-only searches also need an author in the document.
	seen := map[string]bool{}
	for _, hint := range []string{title, modelTitle, TitleFromFilename(in.Path), TitleFromText(front)} {
		key := titleKey(hint)
		if seen[key] || !usefulTitle(hint) || (key != titleKey(title) && !strings.Contains(header, key)) {
			continue
		}
		seen[key] = true
		hit, err := r.lookupTitle(hint)
		if err != nil {
			return reviewRecord(in.Path, err.Error())
		}
		if !supported(hit) || !modelSupports(hit) || !confirmsIDs(hit, ids) {
			continue
		}
		if authorInHeader(hit, front) {
			return hit
		}
	}
	return reviewRecord(in.Path, NoMatch)
}

// Try each configured model once. A valid reply ends failover. Conflicting
// catalogue evidence is handled by the resolver, never by polling more models.
func (r *Resolver) modelHints(in ResolveInput, front string) (searchHints, bool, error) {
	if len(r.Models) == 0 {
		return searchHints{}, false, errors.New("configure an AI model and API key")
	}
	if in.PDFPath == "" && front == "" {
		return searchHints{}, false, errors.New("no text available for AI identification")
	}
	var lastErr error
	for _, model := range r.Models {
		var err error
		if in.PDFPath != "" || front != "" {
			var hints searchHints
			hints, err = model.searchHints(front, in.PDFPath)
			if err == nil {
				if hints.Title != "" || hints.IDs != (IDs{}) {
					return hints, in.PDFPath != "", nil
				}
				// An empty but valid reply can also mean this is a supplement.
				lastErr = nil
				continue
			}
		}
		if err != nil {
			lastErr = err
			if r.OnModelError != nil {
				r.OnModelError(model.Model, err)
			}
		}
	}
	return searchHints{}, false, lastErr
}

func authorInHeader(rec Record, front string) bool {
	// Match complete surname tokens in the opening excerpt.
	words := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }), " ")
	}
	tokens := " " + strings.ReplaceAll(words(front), words(rec.Title), " ") + " "
	for _, c := range rec.Creators {
		family := strings.ToLower(strings.TrimSpace(c.LastName))
		if utf8.RuneCountInString(family) < 2 {
			continue
		}
		if strings.Contains(tokens, " "+family+" ") || (looksChineseName(family) && strings.Contains(tokens, family)) {
			return true
		}
	}
	return false
}

func (r *Resolver) lookupTitle(title string) (Record, error) {
	var cr, pm Record
	var err error
	if r.Crossref != nil {
		cr, err = r.Crossref.byTitle(title)
		if errors.Is(err, errAmbiguous) {
			return Record{}, err
		}
	}
	if r.PubMed != nil {
		term := "\"" + strings.ReplaceAll(title, "\"", "") + "\"[Title]"
		hit, err := r.PubMed.byQuery(term)
		if errors.Is(err, errAmbiguous) {
			return Record{}, err
		}
		if err == nil && titleKey(hit.Title) == titleKey(title) {
			pm = hit
		}
	}
	return combineRecords(cr, pm)
}

func (r *Resolver) lookupIDs(ids IDs) (Record, error) {
	var cr, pm Record
	if ids.DOI != "" && r.Crossref != nil {
		cr, _ = r.Crossref.LookupDOI(ids.DOI)
	}
	if r.PubMed != nil {
		switch {
		case ids.PMID != "":
			pm, _ = r.PubMed.ByPMID(ids.PMID)
		case ids.PMCID != "":
			pm, _ = r.PubMed.ByPMCID(ids.PMCID)
		case ids.DOI != "":
			pm, _ = r.PubMed.ByDOI(ids.DOI)
		}
	}
	rec, err := combineRecords(cr, pm)
	if err != nil || rec.Title == "" {
		return rec, err
	}
	if !confirmsIDs(rec, ids) {
		return Record{}, errors.New("catalogue did not confirm all supplied identifiers")
	}
	return rec, nil
}

func confirmsIDs(rec Record, ids IDs) bool {
	return (ids.DOI == "" || strings.EqualFold(rec.DOI, ids.DOI)) &&
		(ids.PMID == "" || rec.PMID == ids.PMID) &&
		(ids.PMCID == "" || strings.EqualFold(rec.PMCID, ids.PMCID))
}

func combineRecords(cr, pm Record) (Record, error) {
	if cr.Title == "" {
		return pm, nil
	}
	if pm.Title == "" {
		return cr, nil
	}
	if !RecordsAgree(cr, pm) {
		return Record{}, errors.New("Crossref/PubMed disagree")
	}
	rec := mergeVerified(cr, pm)
	rec.Source = "crossref+pubmed"
	return rec, nil
}

func RecordsAgree(a, b Record) bool {
	if a.DOI != "" && b.DOI != "" {
		return strings.EqualFold(a.DOI, b.DOI)
	}
	return usefulTitle(a.Title) && titleKey(a.Title) == titleKey(b.Title)
}

func mergeVerified(cr, pm Record) Record {
	out := cr // Crossref fields preferred when both agree
	if out.DOI == "" {
		out.DOI = pm.DOI
	}
	if out.PMID == "" {
		out.PMID = pm.PMID
	}
	if out.PMCID == "" {
		out.PMCID = pm.PMCID
	}
	if out.AbstractNote == "" {
		out.AbstractNote = pm.AbstractNote
	}
	if out.Date == "" {
		out.Date = pm.Date
	}
	if out.PublicationTitle == "" {
		out.PublicationTitle = pm.PublicationTitle
	}
	if len(out.Creators) == 0 {
		out.Creators = pm.Creators
	}
	return out
}
