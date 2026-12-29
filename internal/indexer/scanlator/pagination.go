package scanlator

import (
	"bytes"
	"context"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
)

const (
	maxBinarySearchPages = 200
	maxBinarySearchHops  = 10
	maxBoundaryExpand    = 3
)

var firstIntegerRE = regexp.MustCompile(`(\d+)`)

type chapterPageFetch struct {
	entries []indexer.ChapterEntry
	body    []byte
}

type chapterPager struct {
	engine        *Engine
	def           Definition
	baseSeriesURL string
	target        *float64
	maxPages      int
	proxies       BrowserProxies
	allEntries    []indexer.ChapterEntry
	seenURLs      map[string]struct{}
}

func (e *Engine) listChaptersPaginated(
	ctx context.Context,
	def Definition,
	seriesURL string,
	targetChapter *float64,
	seasonOffsets map[int]int,
	maxPages int,
	proxies BrowserProxies,
) ([]indexer.ChapterEntry, error) {
	pager := &chapterPager{
		engine:        e,
		def:           def,
		baseSeriesURL: strings.TrimSpace(seriesURL),
		target:        targetChapter,
		maxPages:      maxPages,
		proxies:       proxies,
	}

	p1, err := e.fetchChapterPageWithBody(ctx, def, pager.baseSeriesURL, targetChapter, proxies)
	if err != nil {
		return nil, err
	}

	pager.allEntries = make([]indexer.ChapterEntry, 0, max(len(p1.entries), 32))
	pager.seenURLs = make(map[string]struct{}, max(len(p1.entries), 32))
	_, hitOnPage1 := pager.appendPage(p1.entries)

	hasPaging := strings.TrimSpace(def.Chapters.PageParam) != "" && strings.TrimSpace(def.Chapters.Request.BrowserEval) == ""
	if hasPaging && maxPages > 1 {
		switch {
		case targetChapter == nil:
			pager.walkSequential(ctx)
		case hitOnPage1:
			pager.expandRight(ctx, 1, *targetChapter, p1.entries)
		default:
			pager.searchTarget(ctx, *targetChapter, p1)
		}
	}

	if def.Chapters.Reverse {
		slices.Reverse(pager.allEntries)
	}
	normalizeSeasonalChapters(pager.allEntries, seasonOffsets)
	if def.Chapters.DedupeEnabled() {
		pager.allEntries = dedupeChapterEntries(pager.allEntries)
	}

	return pager.allEntries, nil
}

// normalizeSeasonalChapters converts multi-season resetting episode numbers (e.g. S1 Ep 1..206.5
// followed by S2 Ep 1..72) into continuous absolute chapter numbers using floor(max(prev season))
// with optional external hintOffsets (from MangaUpdates) for S2-only or paginated lists.
func normalizeSeasonalChapters(entries []indexer.ChapterEntry, hintOffsets map[int]int) {
	seasons, minNum, maxNum := collectSeasonBounds(entries)
	if len(seasons) == 0 {
		return
	}

	offsets := computeSeasonOffsets(seasons, minNum, maxNum, hintOffsets)
	if len(offsets) == 0 {
		return
	}

	for i := range entries {
		ch := &entries[i]
		if ch.SeasonNumber == nil || ch.NumberNumeric == nil {
			continue
		}
		abs := domain.ApplySeasonOffset(ch.SeasonNumber, *ch.NumberNumeric, offsets)
		if abs != *ch.NumberNumeric {
			v := abs
			ch.NumberNumeric = &v
			ch.NumberDisplay = domain.FormatChapterNumber(v)
		}
	}
}

func collectSeasonBounds(entries []indexer.ChapterEntry) (seasons []int, minNum, maxNum map[int]float64) {
	minNum = make(map[int]float64)
	maxNum = make(map[int]float64)
	for _, ch := range entries {
		if ch.SeasonNumber == nil || ch.NumberNumeric == nil {
			continue
		}
		s := *ch.SeasonNumber
		n := *ch.NumberNumeric
		if curMin, ok := minNum[s]; !ok || n < curMin {
			minNum[s] = n
		}
		if curMax, ok := maxNum[s]; !ok || n > curMax {
			maxNum[s] = n
		}
	}
	seasons = make([]int, 0, len(maxNum))
	for s := range maxNum {
		seasons = append(seasons, s)
	}
	slices.Sort(seasons)
	return seasons, minNum, maxNum
}

func computeSeasonOffsets(seasons []int, minNum, maxNum map[int]float64, hintOffsets map[int]int) map[int]int {
	offsets := make(map[int]int)
	running := 0
	for _, s := range seasons {
		if s == 1 {
			running = int(math.Floor(maxNum[s]))
			continue
		}
		if running > 0 {
			if minNum[s] <= float64(running) {
				offsets[s] = running
				running += int(math.Floor(maxNum[s]))
			} else {
				running = int(math.Floor(maxNum[s]))
			}
			continue
		}
		if hint := hintOffsets[s]; hint > 0 && minNum[s] <= float64(hint) {
			offsets[s] = hint
			running = hint + int(math.Floor(maxNum[s]))
		}
	}
	return offsets
}

func (p *chapterPager) appendPage(entries []indexer.ChapterEntry) (added int, hitTarget bool) {
	return appendUniqueChapters(&p.allEntries, p.seenURLs, entries, p.target)
}

func (p *chapterPager) fetchPage(ctx context.Context, pageNum int) (chapterPageFetch, error) {
	pageURL := p.baseSeriesURL
	if pageNum > 1 {
		pageURL = appendPageQuery(p.baseSeriesURL, p.def.Chapters.PageParam, pageNum)
	}
	return p.engine.fetchChapterPageWithBody(ctx, p.def, pageURL, p.target, p.proxies)
}

func (p *chapterPager) walkSequential(ctx context.Context) {
	for pageNum := 2; pageNum <= p.maxPages; pageNum++ {
		pg, err := p.fetchPage(ctx, pageNum)
		if err != nil {
			break
		}
		if added, _ := p.appendPage(pg.entries); added == 0 {
			break
		}
	}
}

func (p *chapterPager) searchTarget(ctx context.Context, target float64, p1 chapterPageFetch) {
	p1First, p1Last, ok := firstAndLastChapterNum(p1.entries)
	if !ok {
		return
	}
	if p1First > p1Last && target > p1First {
		return // Descending list and target is newer than page 1's newest chapter.
	}
	if p1Last > p1First && target < p1First {
		return // Ascending list and target is older than page 1's first chapter.
	}

	totalPages := extractTotalPages(p1.body, p.def.Chapters, len(p1.entries))
	lo, hi := 2, totalPages
	if hi < 2 {
		lo, hi = p.probeUpperBound(ctx, target, p1First)
		if lo > hi {
			return
		}
	}

	p.binarySearch(ctx, target, p1First, p1Last, lo, hi)
}

func (p *chapterPager) probeUpperBound(ctx context.Context, target, p1First float64) (lo, hi int) {
	capPage := min(max(p.maxPages, 32), maxBinarySearchPages)
	prev := 1
	probe := 2
	for probe <= capPage {
		pg, err := p.fetchPage(ctx, probe)
		if err != nil || len(pg.entries) == 0 {
			return prev + 1, probe - 1
		}
		added, hit := p.appendPage(pg.entries)
		if hit {
			p.expandBoth(ctx, probe, target, pg.entries)
			return 1, 0 // signal done
		}
		if added == 0 {
			return prev + 1, probe - 1
		}
		gFirst, gLast, ok := firstAndLastChapterNum(pg.entries)
		if !ok {
			return 1, 0
		}
		isDesc := detectDescending(gFirst, gLast, p1First)
		if (isDesc && target > gFirst) || (!isDesc && target < gFirst) {
			return prev + 1, probe - 1
		}
		prev = probe
		probe *= 2
	}
	return prev + 1, capPage
}

func (p *chapterPager) binarySearch(ctx context.Context, target, p1First, p1Last float64, lo, hi int) {
	loVal, hiVal := p1Last, 1.0
	tried := make(map[int]struct{}, maxBinarySearchHops)

	for hop := 0; hop < maxBinarySearchHops && lo <= hi; hop++ {
		guess := chooseSearchPage(hop, lo, hi, target, p1First, loVal, hiVal, tried)
		tried[guess] = struct{}{}

		pg, err := p.fetchPage(ctx, guess)
		if err != nil || len(pg.entries) == 0 {
			hi = guess - 1
			continue
		}

		if _, hit := p.appendPage(pg.entries); hit {
			p.expandBoth(ctx, guess, target, pg.entries)
			return
		}

		gFirst, gLast, ok := firstAndLastChapterNum(pg.entries)
		if !ok {
			return
		}
		dir := comparePageToTarget(gFirst, gLast, target, detectDescending(gFirst, gLast, p1First))
		if dir == 0 {
			return // Target falls in a gap within this page.
		}
		if dir > 0 {
			lo = guess + 1
			loVal = gLast
		} else {
			hi = guess - 1
			hiVal = gFirst
		}
	}
}

func (p *chapterPager) expandBoth(ctx context.Context, foundPage int, target float64, foundEntries []indexer.ChapterEntry) {
	first, last, ok := firstAndLastChapterNum(foundEntries)
	if !ok {
		return
	}
	if first == target && foundPage > 1 {
		for step := 1; step <= maxBoundaryExpand && foundPage-step >= 1; step++ {
			pg, err := p.fetchPage(ctx, foundPage-step)
			if err != nil {
				break
			}
			_, hit := p.appendPage(pg.entries)
			if !hit {
				break
			}
			adjFirst, _, adjOK := firstAndLastChapterNum(pg.entries)
			if !adjOK || adjFirst != target {
				break
			}
		}
	}
	if last == target {
		p.expandRight(ctx, foundPage, target, foundEntries)
	}
}

func (p *chapterPager) expandRight(ctx context.Context, foundPage int, target float64, foundEntries []indexer.ChapterEntry) {
	_, last, ok := firstAndLastChapterNum(foundEntries)
	if !ok || last != target {
		return
	}
	for step := 1; step <= maxBoundaryExpand; step++ {
		pg, err := p.fetchPage(ctx, foundPage+step)
		if err != nil {
			break
		}
		_, hit := p.appendPage(pg.entries)
		if !hit {
			break
		}
		_, adjLast, adjOK := firstAndLastChapterNum(pg.entries)
		if !adjOK || adjLast != target {
			break
		}
	}
}

func chooseSearchPage(hop, lo, hi int, target, p1First, loVal, hiVal float64, tried map[int]struct{}) int {
	if hop == 0 && lo < hi && p1First >= target && loVal > hiVal && target <= loVal && target >= hiVal {
		ratio := (loVal - target) / (loVal - hiVal)
		est := lo + int(math.Round(ratio*float64(hi-lo)))
		est = max(lo, min(hi, est))
		if _, seen := tried[est]; !seen {
			return est
		}
	}
	mid := lo + (hi-lo)/2
	if _, seen := tried[mid]; !seen {
		return mid
	}
	for p := lo; p <= hi; p++ {
		if _, seen := tried[p]; !seen {
			return p
		}
	}
	return mid
}

func detectDescending(pageFirst, pageLast, page1First float64) bool {
	if pageFirst > pageLast {
		return true
	}
	if pageLast > pageFirst {
		return false
	}
	return pageFirst < page1First
}

// comparePageToTarget returns +1 if target is on a higher page number, -1 if lower, or 0 if in a gap on this page.
func comparePageToTarget(pageFirst, pageLast, target float64, isDesc bool) int {
	if isDesc {
		if target < pageLast {
			return 1
		}
		if target > pageFirst {
			return -1
		}
		return 0
	}
	if target > pageLast {
		return 1
	}
	if target < pageFirst {
		return -1
	}
	return 0
}

func extractTotalPages(body []byte, spec ChaptersSpec, page1Count int) int {
	if len(body) == 0 || (strings.TrimSpace(spec.TotalItemsSelector) == "" && strings.TrimSpace(spec.LastPageSelector) == "") {
		return 0
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return 0
	}
	if maxP := extractLastPageFromDoc(doc, spec.LastPageSelector); maxP > 0 {
		return min(maxP, maxBinarySearchPages)
	}
	return extractTotalItemsPages(doc, spec, page1Count)
}

func extractLastPageFromDoc(doc *goquery.Document, selector string) int {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return 0
	}
	maxP := 0
	doc.Find(sel).Each(func(_ int, s *goquery.Selection) {
		if m := firstIntegerRE.FindStringSubmatch(s.Text()); len(m) > 1 {
			if n, pErr := strconv.Atoi(m[1]); pErr == nil && n > maxP {
				maxP = n
			}
		}
	})
	return maxP
}

func extractTotalItemsPages(doc *goquery.Document, spec ChaptersSpec, page1Count int) int {
	sel := strings.TrimSpace(spec.TotalItemsSelector)
	if sel == "" || page1Count <= 0 {
		return 0
	}
	txt := strings.TrimSpace(doc.Find(sel).First().Text())
	re := firstIntegerRE
	if rawRE := strings.TrimSpace(spec.TotalItemsRegex); rawRE != "" {
		if compiled, cErr := regexp.Compile(rawRE); cErr == nil {
			re = compiled
		}
	}
	m := re.FindStringSubmatch(txt)
	if len(m) <= 1 {
		return 0
	}
	totalItems, err := strconv.Atoi(m[1])
	if err != nil || totalItems <= 0 {
		return 0
	}
	pages := (totalItems + page1Count - 1) / page1Count
	return min(max(pages, 1), maxBinarySearchPages)
}

func appendPageQuery(rawURL, param string, pageNum int) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set(strings.TrimSpace(param), strconv.Itoa(pageNum))
	u.RawQuery = q.Encode()
	return u.String()
}

func firstAndLastChapterNum(entries []indexer.ChapterEntry) (first, last float64, ok bool) {
	for _, e := range entries {
		if e.NumberNumeric == nil {
			continue
		}
		if !ok {
			first = *e.NumberNumeric
			ok = true
		}
		last = *e.NumberNumeric
	}
	return first, last, ok
}
