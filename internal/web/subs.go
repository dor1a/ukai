package web

import (
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dor1a/ukai/internal/jobs"
	"github.com/dor1a/ukai/internal/store"
	"github.com/dor1a/ukai/internal/subs"
	"github.com/dor1a/ukai/internal/ytdlp"
)

// Subs is what the subscription pages need from the subscription manager.
type Subs interface {
	Add(rawURL, name string, mode store.SubMode, kind store.Kind, quality string) (store.Sub, error)
	Check(id string) error
	SetPaused(id string, paused bool) error
	Remove(id string) error
	List() []subs.View
}

// subHeights are the caps offered for a subscription's videos. A lookup
// cannot list them, since they apply to every video of the channel.
var subHeights = []int{2160, 1440, 1080, 720, 480, 360, 240, 144}

// UseSubs turns the subscription pages on. interval is shown on them.
func (s *Server) UseSubs(m Subs, interval time.Duration) {
	s.subs = m
	s.subsInterval = interval
}

// subForm is what the add form posts.
type subForm struct {
	URL, Name, Mode, Kind, VideoQuality, AudioQuality string
}

type subsPage struct {
	Version string
	User    *account
	Page    string
	Back    string
	Form    subForm
	Heights []ytdlp.Option
	MP3     []ytdlp.Option
	List    subsList
	Error   string
}

type subsList struct {
	Subs []subRow
	// Query keeps the pages shown when the list refreshes, and Pages hold
	// them for the forms under it (see subPages).
	Query    string
	Pages    map[string]int
	Checking bool
	// Active is set while a subscription's download is queued or running,
	// so the list refreshes as it goes.
	Active   bool
	Interval string
	Error    string
}

type subRow struct {
	ID, Name, URL, Mode, Kind, Quality string
	Paused, Checking                   bool
	Status, Error, Added               string
	// Avatar is the channel's picture; without one, Initial and Tone draw
	// the round badge. Detail is the folder and URL.
	Avatar  string
	Initial string
	Tone    int
	Detail  string
	// Jobs are one page of the subscription's downloads, folded under it
	// unless one is queued or running (Open): the running ones first, then
	// the queued, then the finished, each newest first, subPage to a page.
	// Total counts them all; Page and Pages say where the list is, and
	// PrevURL and NextURL are the query of the page before and after it, ""
	// when there is none. Finished counts the ones that can be cleared,
	// FinishedFiles those with downloaded files.
	Jobs          []row
	Total         int
	Page, Pages   int
	PrevURL       string
	NextURL       string
	Open          bool
	Running       int
	Finished      int
	FinishedFiles int
	// Upto is when the last finished one finished, as in listData.
	Upto string
}

// subPage is how many of a subscription's downloads one page of its list shows.
const subPage = 20

// subsForm bounds a form posted under the subscriptions, which carries the
// page of every list past its first, a field each (see subPages).
const subsForm = 256 << 10

// subPages reads which page of each subscription's list to show, as p.<ID>
// in the request's query or form: a link and the refresh carry it in the
// address, a button under the list in hidden fields. A request without any
// shows every list from its first page. A list's own page links name page 1
// too, so a list a request names is shown open (see subsList).
func subPages(r *http.Request) map[string]int {
	// A bad query or form still leaves what could be read.
	_ = r.ParseForm()
	return pagesIn(r.Form)
}

// pagesIn reads the p.<ID> pages out of a query or form.
func pagesIn(q url.Values) map[string]int {
	pages := map[string]int{}
	for k, v := range q {
		if id, ok := strings.CutPrefix(k, "p."); ok && id != "" && len(v) > 0 {
			if n, err := strconv.Atoi(v[0]); err == nil && n > 0 {
				pages[id] = n
			}
		}
	}
	return pages
}

// pageQuery is the query that shows these pages past the first, with the
// subscription id on page, its first page too, or "" for every list on its
// first page.
func pageQuery(pages map[string]int, id string, page int) string {
	v := url.Values{}
	for k, n := range pages {
		if k != id && n > 1 {
			v.Set("p."+k, strconv.Itoa(n))
		}
	}
	if id != "" && page > 0 {
		v.Set("p."+id, strconv.Itoa(page))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// subsList builds the list. poll makes it refresh once more even when no
// check is running yet, after a button that starts one. pages says which
// page of each subscription's downloads to show (see subPages).
func (s *Server) subsList(lg lang, errMsg string, poll bool, pages map[string]int) subsList {
	l := subsList{Interval: shortDuration(lg, s.subsInterval), Error: errMsg, Checking: poll}
	bySub := map[string][]jobs.View{}
	for _, v := range s.jobs.List() {
		if v.Sub != "" {
			bySub[v.Sub] = append(bySub[v.Sub], v)
		}
	}
	for _, v := range s.subs.List() {
		r := subRow{
			ID:       v.ID,
			Name:     cmpOr(v.Name, v.URL),
			URL:      v.URL,
			Mode:     lg.T(map[store.SubMode]string{store.SubAll: "Everything", store.SubNew: "New only"}[v.Mode]),
			Kind:     lg.T(label(string(v.Kind))),
			Quality:  qualityText(lg, v.Kind == store.KindAudio, v.Quality),
			Paused:   v.Paused,
			Checking: v.Checking,
			Error:    lg.saved(checkErrors, v.CheckError),
			Added:    v.CreatedAt.Local().Format("2006-01-02"),
		}
		r.Avatar = httpsURL(v.Avatar)
		r.Initial, r.Tone = initial(r.Name), tone(r.Name)
		var detail []string
		if v.Folder != "" {
			detail = append(detail, lg.F("Folder %s", v.Folder))
		}
		detail = append(detail, strings.TrimPrefix(strings.TrimPrefix(v.URL, "https://"), "www."))
		r.Detail = strings.Join(detail, " · ")
		now := s.clock()
		parts := []string{lg.F("%d queued", v.Queued)}
		switch {
		case v.CheckedAt.IsZero():
			parts = append(parts, lg.T("not checked yet"))
		default:
			parts = append(parts, lg.F("checked %s", ago(lg, v.CheckedAt, now)))
		}
		switch next := v.CheckedAt.Add(s.subsInterval).Sub(now); {
		case v.Paused, v.Checking:
		case v.CheckedAt.IsZero() || next <= 0:
			parts = append(parts, lg.T("check due"))
		default:
			parts = append(parts, lg.F("next in %s", until(lg, next)))
		}
		if !v.Ready && v.Mode == store.SubNew && v.CheckError == "" {
			parts = append(parts, lg.T("noting what the channel already has"))
		}
		r.Status = strings.Join(parts, " · ")
		var latest time.Time
		var running, queued, finished []row
		for _, jv := range bySub[v.ID] {
			jr := s.toRow(lg, jv)
			// The row sits under its subscription, which names it already.
			jr.Sub, jr.Target, jr.From = "", "#subs", "subs"
			// The running ones lead the first page: a check queues many at
			// once, and the oldest of them runs first.
			switch jv.State {
			case store.Running:
				running = append(running, jr)
			case store.Queued:
				queued = append(queued, jr)
			default:
				finished = append(finished, jr)
			}
			switch {
			case jv.Active():
				r.Running++
			default:
				r.Finished++
				if len(jv.Files) > 0 {
					r.FinishedFiles++
				}
				if jv.FinishedAt.After(latest) {
					latest = jv.FinishedAt
				}
			}
		}
		if r.Finished > 0 {
			r.Upto = latest.UTC().Format(time.RFC3339Nano)
		}
		all := slices.Concat(running, queued, finished)
		r.Total = len(all)
		r.Pages = max(1, (len(all)+subPage-1)/subPage)
		page, named := pages[v.ID]
		r.Page = min(max(page, 1), r.Pages)
		r.Jobs = all[(r.Page-1)*subPage : min(r.Page*subPage, len(all))]
		// Without scripts a page link loads the whole page, which would fold
		// the list it was clicked in.
		r.Open = r.Running > 0 || named
		l.Active = l.Active || r.Running > 0
		l.Subs = append(l.Subs, r)
		if v.Checking {
			l.Checking = true
		}
	}
	// The pages shown past the first: the links and the refresh carry them in
	// the address, the buttons under the lists in hidden fields.
	l.Pages = map[string]int{}
	for _, r := range l.Subs {
		if r.Page > 1 {
			l.Pages[r.ID] = r.Page
		}
	}
	for i := range l.Subs {
		r := &l.Subs[i]
		r.PrevURL = pageQuery(l.Pages, r.ID, r.Page-1)
		r.NextURL = pageQuery(l.Pages, r.ID, r.Page+1)
		for j := range r.Jobs {
			r.Jobs[j].Pages = l.Pages
		}
	}
	l.Query = pageQuery(l.Pages, "", 0)
	return l
}

// until says how long d is, e.g. "5h 57m", rounded up to a minute.
func until(l lang, d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	if m >= 60 {
		return l.F("%dh %dm", m/60, m%60)
	}
	return l.F("%dm", m)
}

// initial is the first letter of name in upper case.
func initial(name string) string {
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	return "?"
}

// tone picks one of six badge colours from name, the same one every time.
func tone(name string) int {
	h := fnv.New32a()
	h.Write([]byte(name))
	return int(h.Sum32() % 6)
}

// shortDuration prints 6h0m0s as 6h and 1h30m0s as 1h 30m. The interval is
// whole minutes, from 10m to 168h.
func shortDuration(l lang, d time.Duration) string {
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case h > 0 && m > 0:
		return l.F("%dh %dm", h, m)
	case h > 0:
		return l.F("%dh", h)
	}
	return l.F("%dm", m)
}

func (s *Server) subsPage(r *http.Request, f subForm, errMsg string) subsPage {
	p := subsPage{Version: s.version, User: s.account(r), Page: "subs", Back: "/subs", Form: f, List: s.subsList(requestLang(r), "", false, subPages(r)), Error: errMsg}
	if p.Form.VideoQuality == "" {
		p.Form.VideoQuality = "best"
	}
	if p.Form.AudioQuality == "" {
		p.Form.AudioQuality = "best"
	}
	for _, h := range subHeights {
		q := strconv.Itoa(h)
		p.Heights = append(p.Heights, ytdlp.Option{Value: q, Label: q + "p"})
	}
	for _, kbps := range ytdlp.MP3Bitrates {
		q := "mp3-" + strconv.Itoa(kbps)
		p.MP3 = append(p.MP3, ytdlp.Option{Value: q, Label: ytdlp.QualityLabel(true, q)})
	}
	return p
}

func (s *Server) subsIndex(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		http.NotFound(w, r)
		return
	}
	p := s.subsPage(r, subForm{}, "")
	// An address with pages the lists no longer have (a clear since, or one
	// typed in) moves to the pages shown, so a reload shows them again.
	if pageQuery(subPages(r), "", 0) != p.List.Query {
		http.Redirect(w, r, "/subs"+p.List.Query, http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "subs-page", p)
}

func (s *Server) subsFragment(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		http.NotFound(w, r)
		return
	}
	s.renderSubs(w, r, s.subsList(requestLang(r), "", false, subPages(r)))
}

// renderSubs answers an htmx request with the list, and keeps the page's
// address on the pages it shows, so a reload shows what is on screen: a page
// a clear left empty is the one before it. A button or the list's own
// refresh replaces the address when it says other pages. A page link puts
// its own address in the history, unless the page it asked for has gone
// since (a clear in another tab).
func (s *Server) renderSubs(w http.ResponseWriter, r *http.Request, l subsList) {
	if r.Method == http.MethodPost || r.Header.Get("HX-Trigger") == "subs" {
		u, err := url.Parse(r.Header.Get("HX-Current-URL"))
		if err == nil && u.Path == "/subs" && pageQuery(pagesIn(u.Query()), "", 0) != l.Query {
			w.Header().Set("HX-Replace-Url", "/subs"+l.Query)
		}
	} else if pageQuery(subPages(r), "", 0) != l.Query {
		w.Header().Set("HX-Push-Url", "/subs"+l.Query)
	}
	s.render(w, r, http.StatusOK, "subs", l)
}

func (s *Server) subscribe(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, subsForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := subForm{
		URL:          r.PostFormValue("url"),
		Name:         r.PostFormValue("name"),
		Mode:         r.PostFormValue("mode"),
		Kind:         cmpOr(r.PostFormValue("kind"), string(store.KindVideo)),
		VideoQuality: r.PostFormValue("video_quality"),
		AudioQuality: r.PostFormValue("audio_quality"),
	}
	quality := f.VideoQuality
	if f.Kind == string(store.KindAudio) {
		quality = f.AudioQuality
	}
	_, err := s.subs.Add(f.URL, f.Name, store.SubMode(cmpOr(f.Mode, string(store.SubAll))), store.Kind(f.Kind), quality)
	l := requestLang(r)
	msg := s.subsMessage(l, err)
	switch {
	case isHTMX(r) && msg != "":
		w.Header().Set("X-Ukai-Error", "1")
		s.renderSubs(w, r, s.subsList(l, msg, false, subPages(r)))
	case isHTMX(r):
		s.renderSubs(w, r, s.subsList(l, "", true, subPages(r)))
	case msg != "":
		s.render(w, r, http.StatusBadRequest, "subs-page", s.subsPage(r, f, msg))
	default:
		http.Redirect(w, r, "/subs"+pageQuery(subPages(r), "", 0), http.StatusSeeOther)
	}
}

func (s *Server) subCheck(w http.ResponseWriter, r *http.Request) {
	s.subAct(w, r, true, func(id string) error { return s.subs.Check(id) })
}

func (s *Server) subPause(w http.ResponseWriter, r *http.Request) {
	s.subAct(w, r, false, func(id string) error { return s.subs.SetPaused(id, true) })
}

func (s *Server) subResume(w http.ResponseWriter, r *http.Request) {
	s.subAct(w, r, false, func(id string) error { return s.subs.SetPaused(id, false) })
}

func (s *Server) subRemove(w http.ResponseWriter, r *http.Request) {
	s.subAct(w, r, false, func(id string) error { return s.subs.Remove(id) })
}

// subAct runs one subscription button and shows the list again. starts says
// the button starts a check, so the list refreshes to show it.
func (s *Server) subAct(w http.ResponseWriter, r *http.Request, starts bool, do func(id string) error) {
	if s.subs == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, subsForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	err := do(r.PathValue("id"))
	s.subsAfter(w, r, err, s.subsMessage(requestLang(r), err), starts)
}

// subsAfter answers a button on the Subscriptions page with the list again,
// or without scripts with the page and the error. starts says the button
// started a check, so the list refreshes to show it.
func (s *Server) subsAfter(w http.ResponseWriter, r *http.Request, err error, msg string, starts bool) {
	switch {
	case isHTMX(r):
		s.renderSubs(w, r, s.subsList(requestLang(r), msg, starts && err == nil, subPages(r)))
	case errors.Is(err, subs.ErrNotFound), errors.Is(err, jobs.ErrNotFound):
		s.render(w, r, http.StatusNotFound, "subs-page", s.subsPage(r, subForm{}, msg))
	case msg != "":
		s.render(w, r, http.StatusConflict, "subs-page", s.subsPage(r, subForm{}, msg))
	default:
		http.Redirect(w, r, "/subs"+pageQuery(subPages(r), "", 0), http.StatusSeeOther)
	}
}

// subClear takes a subscription's finished downloads off its list, and
// deletes their files too when the form posts files=1.
func (s *Server) subClear(w http.ResponseWriter, r *http.Request) {
	if s.subs == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, subsForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	if !slices.ContainsFunc(s.subs.List(), func(v subs.View) bool { return v.ID == id }) {
		err := subs.ErrNotFound
		s.subsAfter(w, r, err, s.subsMessage(requestLang(r), err), false)
		return
	}
	shown := shownBefore(r)
	_, err := s.jobs.ClearFinished(deleteFiles(r), func(sub string, at time.Time) bool { return sub == id && shown(at) })
	s.subsAfter(w, r, err, s.userMessage(requestLang(r), err), false)
}

// liveSubs holds the ID of every subscription, and is nil when
// subscriptions are off.
func (s *Server) liveSubs() map[string]bool {
	if s.subs == nil {
		return nil
	}
	live := map[string]bool{}
	for _, v := range s.subs.List() {
		live[v.ID] = true
	}
	return live
}

// onDownloads reports whether a job with this subscription ID belongs on the
// Downloads list: one no subscription queued, or one whose subscription is
// gone and so has no row to sit under.
func onDownloads(live map[string]bool) func(sub string) bool {
	return func(sub string) bool { return sub == "" || !live[sub] }
}

// subsMessage turns a subscription error into text for the page.
func (s *Server) subsMessage(l lang, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, subs.ErrBadMode), errors.Is(err, subs.ErrBadQuality), errors.Is(err, subs.ErrExists),
		errors.Is(err, subs.ErrNotFound), errors.Is(err, jobs.ErrBadURL), errors.Is(err, jobs.ErrBadKind):
		return l.T(label(err.Error()) + ".")
	case errors.Is(err, subs.ErrSave):
		return l.T(label(err.Error()) + ". See the ukai log.")
	default:
		s.log.Error("subscription request failed", "err", err)
		return l.T("Something went wrong on the server. See the ukai log.")
	}
}
