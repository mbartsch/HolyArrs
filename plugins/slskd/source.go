package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

type feedCall struct{ Method, Path, Query string }
type feedAnswer struct {
	Status int    `json:"status"`
	Type   string `json:"type"`
	Body   []byte `json:"body"`
}
type descriptor struct {
	OfferID string `json:"offer_id"`
}
type searchResponse struct {
	Username string       `json:"username"`
	Files    []remoteFile `json:"files"`
}

var discFolder = regexp.MustCompile(`(?i)^(cd|disc|disk)[ _.-]*[0-9]+$`)
var keyPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (p *plugin) release(ctx context.Context, j hookJob) (any, error) {
	if j.Op != "fetch" {
		return nil, errors.New("unsupported source operation")
	}
	var c feedCall
	if err := json.Unmarshal(j.Payload, &c); err != nil {
		return nil, errors.New("invalid source request")
	}
	if c.Method != "GET" {
		return feedAnswer{Status: 405}, nil
	}
	if id, ok := strings.CutPrefix(c.Path, "/get/"); ok {
		if !keyPattern.MatchString(id) {
			return feedAnswer{Status: 404}, nil
		}
		p.store.mu.Lock()
		_, exists := p.store.state.Offers[id]
		p.store.mu.Unlock()
		if !exists {
			return nil, errors.New("search result expired; search again")
		}
		b, _ := json.Marshal(descriptor{id})
		return feedAnswer{200, "application/json", b}, nil
	}
	if c.Path != "/api" {
		return feedAnswer{Status: 404}, nil
	}
	q, err := url.ParseQuery(c.Query)
	if err != nil {
		return nil, errors.New("invalid source query")
	}
	if q.Get("t") == "caps" {
		return feedAnswer{200, "application/xml", []byte(`<?xml version="1.0"?><caps><server title="Soulseek (slskd)"/><limits max="200" default="100"/><searching><search available="yes" supportedParams="q"/><music-search available="yes" supportedParams="q,artist,album"/></searching><categories><category id="3000" name="Audio"/></categories></caps>`)}, nil
	}
	if q.Get("t") != "search" && q.Get("t") != "music" {
		return nil, errors.New("only music searches are supported")
	}
	text := strings.TrimSpace(strings.Join([]string{q.Get("artist"), q.Get("album"), q.Get("q")}, " "))
	var offers []offer
	if text != "" {
		if len(text) > 500 {
			return nil, errors.New("search text is too long")
		}
		responses, err := p.search(ctx, text)
		if err != nil {
			return nil, err
		}
		offers = groupOffers(responses, q.Get("artist"), text)
	}
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	next := p.store.copy()
	for id, o := range next.Offers {
		if o.Created < time.Now().Add(-30*24*time.Hour).Unix() {
			delete(next.Offers, id)
		}
	}
	// Keep the newest offers without evicting any result from this response.
	if len(next.Offers)+len(offers) > 2000 {
		ids := make([]string, 0, len(next.Offers))
		for id := range next.Offers {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return next.Offers[ids[i]].Created < next.Offers[ids[j]].Created })
		for _, id := range ids {
			if len(next.Offers)+len(offers) <= 2000 {
				break
			}
			delete(next.Offers, id)
		}
	}
	var items []rssItem
	for _, o := range offers {
		id := offerID(o)
		next.Offers[id] = o
		link := "plugin://" + pluginID + "/get/" + id
		var size int64
		for _, f := range o.Files {
			size += f.Size
		}
		items = append(items, rssItem{Title: o.Title, GUID: id, Link: link, Size: size, Category: "3000", Enclosure: enclosure{link, size, "application/json"}, Attrs: []attribute{{"category", "3000"}, {"files", fmt.Sprint(len(o.Files))}}})
	}
	if err := p.store.save(next); err != nil {
		return nil, err
	}
	return rss(items, q), nil
}

func (p *plugin) search(ctx context.Context, text string) ([]searchResponse, error) {
	id := uuid()
	_, err := p.slskd.call(ctx, "POST", "/api/v0/searches", map[string]any{"id": id, "searchText": text, "searchTimeout": 5, "responseLimit": 100, "fileLimit": 10000}, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		p.slskd.call(clean, "DELETE", "/api/v0/searches/"+id, nil, nil)
	}()
	deadline := time.Now().Add(18 * time.Second)
	for time.Now().Before(deadline) {
		if !sleep(ctx, time.Second) {
			return nil, ctx.Err()
		}
		var s struct {
			State string `json:"state"`
		}
		if _, err := p.slskd.call(ctx, "GET", "/api/v0/searches/"+id, nil, &s); err != nil {
			return nil, err
		}
		if strings.Contains(s.State, "Completed") || strings.Contains(s.State, "TimedOut") {
			break
		}
	}
	var responses []searchResponse
	_, err = p.slskd.call(ctx, "GET", "/api/v0/searches/"+id+"/responses", nil, &responses)
	return responses, err
}

func remoteName(s string) string { return strings.ReplaceAll(s, `\`, "/") }

func audioFormat(filename string) string {
	switch strings.ToLower(path.Ext(remoteName(filename))) {
	case ".flac":
		return "FLAC"
	case ".mp3":
		return "MP3"
	case ".m4a":
		return "M4A"
	case ".ogg", ".oga":
		return "OGG"
	case ".opus":
		return "OPUS"
	case ".wav":
		return "WAV"
	case ".aiff", ".aif":
		return "AIFF"
	}
	return ""
}

func validFile(f remoteFile) bool {
	n := remoteName(f.Filename)
	if f.Size <= 0 || f.Size > 1<<40 || len(n) > 2000 || audioFormat(n) == "" {
		return false
	}
	for _, c := range n {
		if unicode.IsControl(c) {
			return false
		}
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." || part == "." {
			return false
		}
	}
	base := path.Base(n)
	return base != "/" && base != "." && !strings.ContainsAny(base, `<>:"|?*`) && !strings.HasSuffix(base, ".") && !strings.HasSuffix(base, " ")
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func containsWords(haystack, needle string) bool {
	set := map[string]bool{}
	for _, w := range words(haystack) {
		set[w] = true
	}
	for _, w := range words(needle) {
		if !set[w] {
			return false
		}
	}
	return true
}

func groupOffers(responses []searchResponse, artist, text string) []offer {
	groups := map[string]offer{}
	for _, r := range responses {
		if strings.TrimSpace(r.Username) == "" || len(r.Username) > 500 || strings.IndexFunc(r.Username, unicode.IsControl) >= 0 {
			continue
		}
		for _, f := range r.Files {
			if !validFile(f) {
				continue
			}
			dir := path.Dir(remoteName(f.Filename))
			if dir == "." || dir == "/" {
				continue
			}
			if discFolder.MatchString(path.Base(dir)) {
				dir = path.Dir(dir)
			}
			format := audioFormat(f.Filename)
			key := r.Username + "\x00" + dir + "\x00" + format
			o := groups[key]
			if o.Username == "" {
				title := path.Base(dir)
				if artist != "" && !containsWords(title, artist) {
					title = artist + " - " + title
				}
				o = offer{Username: r.Username, Title: title + " [" + format + "]", Created: time.Now().Unix()}
			}
			o.Files = append(o.Files, f)
			groups[key] = o
		}
	}
	var out []offer
	for _, o := range groups {
		sort.Slice(o.Files, func(i, j int) bool { return o.Files[i].Filename < o.Files[j].Filename })
		seen, unique := map[string]bool{}, []remoteFile{}
		textSeen := ""
		collision := false
		for _, f := range o.Files {
			if len(unique) > 0 && unique[len(unique)-1].Filename == f.Filename {
				continue
			}
			base := strings.ToLower(path.Base(remoteName(f.Filename)))
			if seen[base] {
				collision = true
				break
			}
			seen[base] = true
			unique = append(unique, f)
			textSeen += " " + remoteName(f.Filename)
		}
		// slskd flattens a batch destination. Refuse colliding disc filenames.
		if collision || len(unique) == 0 || len(unique) > 1000 || !containsWords(textSeen, text) {
			continue
		}
		o.Files = unique
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return offerID(out[i]) < offerID(out[j])
	})
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

type attribute struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}
type enclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}
type rssItem struct {
	Title     string      `xml:"title"`
	GUID      string      `xml:"guid"`
	Link      string      `xml:"link"`
	Size      int64       `xml:"size"`
	Category  string      `xml:"category"`
	Enclosure enclosure   `xml:"enclosure"`
	Attrs     []attribute `xml:"torznab:attr"`
}

func rss(items []rssItem, q url.Values) feedAnswer {
	offset, limit := 0, 100
	fmt.Sscan(q.Get("offset"), &offset)
	fmt.Sscan(q.Get("limit"), &limit)
	offset = min(max(offset, 0), len(items))
	limit = min(max(limit, 1), 200)
	v := struct {
		XMLName   xml.Name  `xml:"rss"`
		Version   string    `xml:"version,attr"`
		Namespace string    `xml:"xmlns:torznab,attr"`
		Title     string    `xml:"channel>title"`
		Items     []rssItem `xml:"channel>item"`
	}{Version: "2.0", Namespace: "http://torznab.com/schemas/2015/feed", Title: "Soulseek (slskd)", Items: items[offset:min(offset+limit, len(items))]}
	b, err := xml.Marshal(v)
	if err != nil {
		return feedAnswer{Status: 500}
	}
	return feedAnswer{200, "application/xml", append([]byte(xml.Header), b...)}
}
