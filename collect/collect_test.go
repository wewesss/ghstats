package collect_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/wewesss/ghstats/collect"
	"github.com/wewesss/ghstats/config"
	"github.com/wewesss/ghstats/snapshot"
)

type fake struct {
	t             *testing.T
	repoPages     map[string]map[string]any
	releasePages  map[string]map[string]any
	orgs          []string
	orgRepoPages  map[string]map[string]any
	trafficStatus map[string]int
	trafficDelay  time.Duration
	rateLimited   bool
	trees         map[string]map[string]any
	blobs         map[string]string

	treeCalls    atomic.Int32
	graphQLCalls atomic.Int32
	restCalls    atomic.Int32
	inflight     atomic.Int32
	maxInflight  atomic.Int32
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if got := r.Header.Get("Authorization"); got != "Bearer tok" {
		f.t.Errorf("%s: Authorization = %q", r.URL.Path, got)
	}
	if r.URL.Path == "/graphql" {
		f.serveGraphQL(w, r)
		return
	}
	f.serveREST(w, r)
}

func (f *fake) serveGraphQL(w http.ResponseWriter, r *http.Request) {
	f.graphQLCalls.Add(1)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Errorf("decode request: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cursor, _ := req.Variables["cursor"].(string)
	var data any
	switch {
	case strings.Contains(req.Query, "organization(login"):
		login, _ := req.Variables["login"].(string)
		page, ok := f.orgRepoPages[login+"|"+cursor]
		if !ok {
			f.t.Errorf("unexpected org page %q %q", login, cursor)
		}
		data = page
	case strings.Contains(req.Query, "organizations("):
		nodes := []any{}
		for _, o := range f.orgs {
			nodes = append(nodes, map[string]any{"login": o})
		}
		data = map[string]any{"viewer": map[string]any{"organizations": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false},
			"nodes":    nodes,
		}}}
	case strings.Contains(req.Query, "viewer"):
		page, ok := f.repoPages[cursor]
		if !ok {
			f.t.Errorf("unexpected repo cursor %q", cursor)
		}
		data = page
	case strings.Contains(req.Query, "node(id"):
		id, _ := req.Variables["id"].(string)
		page, ok := f.releasePages[id+"|"+cursor]
		if !ok {
			f.t.Errorf("unexpected release page %q %q", id, cursor)
		}
		data = map[string]any{"node": page}
	default:
		f.t.Errorf("unexpected query %q", req.Query)
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (f *fake) serveREST(w http.ResponseWriter, r *http.Request) {
	f.restCalls.Add(1)
	n := f.inflight.Add(1)
	defer f.inflight.Add(-1)
	for {
		m := f.maxInflight.Load()
		if n <= m || f.maxInflight.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(f.trafficDelay)

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) == 6 && parts[0] == "repos" && parts[3] == "git" {
		f.serveGit(w, parts)
		return
	}
	if len(parts) != 5 || parts[0] != "repos" || parts[3] != "traffic" {
		f.t.Errorf("unexpected REST path %q", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	if got := r.URL.Query().Get("per"); got != "day" {
		f.t.Errorf("per = %q", got)
	}
	if f.rateLimited {
		w.Header().Set("X-RateLimit-Limit", "60")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
		return
	}
	if status := f.trafficStatus[parts[1]+"/"+parts[2]]; status != 0 {
		w.WriteHeader(status)
		fmt.Fprint(w, `{"message":"Resource not accessible"}`)
		return
	}
	entry := `{"timestamp":"2026-11-01T00:00:00Z","count":5,"uniques":2}`
	fmt.Fprintf(w, `{"count":5,"uniques":2,%q:[%s]}`, parts[4], entry)
}

func (f *fake) serveGit(w http.ResponseWriter, parts []string) {
	switch parts[4] {
	case "trees":
		f.treeCalls.Add(1)
		tree, ok := f.trees[parts[1]+"/"+parts[2]+"|"+parts[5]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		json.NewEncoder(w).Encode(tree)
	case "blobs":
		content, ok := f.blobs[parts[5]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		fmt.Fprint(w, content)
	default:
		f.t.Errorf("unexpected git path %v", parts)
		w.WriteHeader(http.StatusNotFound)
	}
}

func treePage(truncated bool, entries ...map[string]any) map[string]any {
	nodes := []any{}
	for _, e := range entries {
		nodes = append(nodes, e)
	}
	return map[string]any{"sha": "t", "tree": nodes, "truncated": truncated}
}

func blobEntry(path string, size int) map[string]any {
	return map[string]any{"path": path, "type": "blob", "size": size, "sha": "sha-" + path, "mode": "100644"}
}

func repoNode(id, name string, releases map[string]any) map[string]any {
	owner, _, _ := strings.Cut(name, "/")
	if releases == nil {
		releases = releasePage(false, "")
	}
	return map[string]any{
		"id":               id,
		"nameWithOwner":    name,
		"owner":            map[string]any{"login": owner},
		"isPrivate":        false,
		"isFork":           false,
		"isArchived":       false,
		"stargazerCount":   3,
		"forkCount":        1,
		"defaultBranchRef": map[string]any{"name": "main"},
		"languages": map[string]any{
			"totalCount": 1,
			"edges":      []any{map[string]any{"size": 1000, "node": map[string]any{"name": "Go"}}},
		},
		"releases": inner(releases),
	}
}

func releasePage(hasNext bool, endCursor string, tags ...string) map[string]any {
	nodes := []any{}
	for _, tag := range tags {
		nodes = append(nodes, map[string]any{
			"tagName":     tag,
			"publishedAt": "2026-10-01T12:00:00Z",
			"releaseAssets": map[string]any{
				"nodes": []any{map[string]any{"name": tag + ".zip", "downloadCount": 10}},
			},
		})
	}
	page := map[string]any{"nodes": nodes}
	pi := map[string]any{"hasNextPage": hasNext}
	if hasNext {
		pi["endCursor"] = endCursor
	}
	page["pageInfo"] = pi
	return map[string]any{"releases": page}
}

func repoPage(hasNext bool, endCursor string, nodes ...map[string]any) map[string]any {
	pi := map[string]any{"hasNextPage": hasNext}
	if hasNext {
		pi["endCursor"] = endCursor
	}
	return map[string]any{
		"viewer": map[string]any{
			"login":     "me",
			"followers": map[string]any{"totalCount": 7},
			"following": map[string]any{"totalCount": 2},
			"repositories": map[string]any{
				"pageInfo": pi,
				"nodes":    nodes,
			},
		},
		"rateLimit": map[string]any{"remaining": 4000, "resetAt": "2026-11-17T11:00:00Z"},
	}
}

func inner(releases map[string]any) map[string]any {
	return releases["releases"].(map[string]any)
}

func newFake(t *testing.T) *fake {
	return &fake{
		t: t,
		repoPages: map[string]map[string]any{
			"": repoPage(true, "c1",
				repoNode("R_3", "me/c", nil),
				repoNode("R_1", "me/a", nil),
			),
			"c1": repoPage(true, "c2",
				repoNode("R_2", "me/b", releasePage(true, "rc1", "v3", "v2")),
				repoNode("R_1", "me/a", nil),
			),
			"c2": repoPage(false, "",
				repoNode("R_4", "org/z", nil),
			),
		},
		releasePages: map[string]map[string]any{
			"R_2|rc1": releasePage(true, "rc2", "v1"),
			"R_2|rc2": releasePage(false, "", "v0"),
		},
		trafficStatus: map[string]int{},
	}
}

func run(t *testing.T, f *fake, opts collect.Options) (snapshot.Snapshot, error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	opts.Token = "tok"
	opts.GraphQLURL = srv.URL + "/graphql"
	opts.RESTURL = srv.URL + "/"
	opts.HTTPClient = srv.Client()
	return collect.Collect(t.Context(), opts)
}

func names(s snapshot.Snapshot) []string {
	out := make([]string, len(s.Repos))
	for i, r := range s.Repos {
		out[i] = r.NameWithOwner
	}
	return out
}

func TestCollectPagesDedupAndSort(t *testing.T) {
	f := newFake(t)
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	snap, err := run(t, f, collect.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(names(snap), ","), "me/a,me/b,me/c,org/z"; got != want {
		t.Fatalf("repos = %s, want %s", got, want)
	}
	if snap.SchemaVersion != snapshot.SchemaVersion || !snap.CollectedAt.Equal(now) {
		t.Fatalf("header = %d %v", snap.SchemaVersion, snap.CollectedAt)
	}
	if snap.Viewer != (snapshot.Viewer{Login: "me", Followers: 7, Following: 2}) {
		t.Fatalf("viewer = %+v", snap.Viewer)
	}
	if len(snap.Errors) != 0 {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	a := snap.Repos[0]
	if a.Stars != 3 || a.Forks != 1 || a.Owner != "me" || len(a.Languages) != 1 || a.Languages[0].Bytes != 1000 {
		t.Fatalf("repo a = %+v", a)
	}
}

func orgRepoPage(hasNext bool, endCursor string, nodes ...map[string]any) map[string]any {
	pi := map[string]any{"hasNextPage": hasNext}
	if hasNext {
		pi["endCursor"] = endCursor
	}
	return map[string]any{"organization": map[string]any{
		"repositories": map[string]any{"pageInfo": pi, "nodes": nodes},
	}}
}

func withPermission(n map[string]any, perm string) map[string]any {
	n["viewerPermission"] = perm
	return n
}

func TestCollectListsWritableOrganizationRepositories(t *testing.T) {
	f := newFake(t)
	f.orgs = []string{"org", "big"}
	f.orgRepoPages = map[string]map[string]any{
		"org|": orgRepoPage(true, "o1",
			withPermission(repoNode("R_4", "org/z", nil), "ADMIN"),
			withPermission(repoNode("R_5", "org/private", nil), "WRITE"),
		),
		"org|o1": orgRepoPage(false, "",
			withPermission(repoNode("R_6", "org/maintained", nil), "MAINTAIN"),
			withPermission(repoNode("R_7", "org/readonly", nil), "READ"),
		),
		"big|": orgRepoPage(false, "",
			withPermission(repoNode("R_8", "big/engine", nil), "READ"),
			withPermission(repoNode("R_9", "big/triaged", nil), "TRIAGE"),
		),
	}
	snap, err := run(t, f, collect.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(names(snap), ","), "me/a,me/b,me/c,org/maintained,org/private,org/z"; got != want {
		t.Fatalf("repos = %s, want %s", got, want)
	}
	if len(snap.Repos[1].Releases) != 4 {
		t.Fatalf("me/b releases = %d, want 4", len(snap.Repos[1].Releases))
	}
}

func TestCollectSkipsOrganizationsWithoutMemberAffiliation(t *testing.T) {
	f := newFake(t)
	f.orgs = []string{"org"}
	snap, err := run(t, f, collect.Options{Affiliations: []string{"OWNER"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(names(snap), ","), "me/a,me/b,me/c,org/z"; got != want {
		t.Fatalf("repos = %s, want %s", got, want)
	}
}

func TestCollectFetchesRemainingReleasePages(t *testing.T) {
	f := newFake(t)
	snap, err := run(t, f, collect.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var b snapshot.Repo
	for _, r := range snap.Repos {
		if r.NameWithOwner == "me/b" {
			b = r
		}
	}
	var tags []string
	for _, rel := range b.Releases {
		tags = append(tags, rel.Tag)
		if len(rel.Assets) != 1 || rel.Assets[0].DownloadCount != 10 {
			t.Fatalf("assets of %s = %+v", rel.Tag, rel.Assets)
		}
	}
	if got, want := strings.Join(tags, ","), "v3,v2,v1,v0"; got != want {
		t.Fatalf("tags = %s, want %s", got, want)
	}
}

func TestCollectTrafficForbiddenIsPartial(t *testing.T) {
	f := newFake(t)
	f.trafficStatus["me/b"] = http.StatusForbidden
	snap, err := run(t, f, collect.Options{Traffic: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Repo != "me/b" || snap.Errors[0].Stage != "traffic" {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	for _, r := range snap.Repos {
		if r.NameWithOwner == "me/b" {
			if r.Traffic != nil {
				t.Fatal("me/b must have no traffic")
			}
			continue
		}
		if r.Traffic == nil || len(r.Traffic.Views) != 1 || len(r.Traffic.Clones) != 1 {
			t.Fatalf("%s traffic = %+v", r.NameWithOwner, r.Traffic)
		}
		v := r.Traffic.Views[0]
		if v.Count != 5 || v.Uniques != 2 || !v.Day.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("%s view = %+v", r.NameWithOwner, v)
		}
	}
}

func TestCollectWithoutTrafficMakesNoRESTCalls(t *testing.T) {
	f := newFake(t)
	snap, err := run(t, f, collect.Options{Traffic: false})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.restCalls.Load(); n != 0 {
		t.Fatalf("REST calls = %d", n)
	}
	for _, r := range snap.Repos {
		if r.Traffic != nil {
			t.Fatalf("%s has traffic", r.NameWithOwner)
		}
	}
}

func TestCollectCancelledContext(t *testing.T) {
	f := newFake(t)
	srv := httptest.NewServer(f)
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := collect.Collect(ctx, collect.Options{
		Token:      "tok",
		GraphQLURL: srv.URL + "/graphql",
		RESTURL:    srv.URL + "/",
		HTTPClient: srv.Client(),
		Traffic:    true,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestCollectCancelledDuringTraffic(t *testing.T) {
	f := newFake(t)
	f.trafficDelay = 200 * time.Millisecond
	srv := httptest.NewServer(f)
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := collect.Collect(ctx, collect.Options{
		Token:       "tok",
		GraphQLURL:  srv.URL + "/graphql",
		RESTURL:     srv.URL + "/",
		HTTPClient:  srv.Client(),
		Traffic:     true,
		Concurrency: 1,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestCollectRespectsConcurrency(t *testing.T) {
	f := newFake(t)
	f.trafficDelay = 20 * time.Millisecond
	var nodes []map[string]any
	for i := range 10 {
		nodes = append(nodes, repoNode(fmt.Sprintf("R_%02d", i), fmt.Sprintf("me/r%02d", i), nil))
	}
	f.repoPages = map[string]map[string]any{"": repoPage(false, "", nodes...)}

	const limit = 3
	snap, err := run(t, f, collect.Options{Traffic: true, Concurrency: limit})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Repos) != 10 || len(snap.Errors) != 0 {
		t.Fatalf("repos=%d errors=%+v", len(snap.Repos), snap.Errors)
	}
	if got := f.restCalls.Load(); got != 20 {
		t.Fatalf("REST calls = %d, want 20", got)
	}
	if got := f.maxInflight.Load(); got < 1 || got > limit {
		t.Fatalf("max in-flight = %d, want within [1, %d]", got, limit)
	}
}

func TestCollectRateLimitStopsRemainingTraffic(t *testing.T) {
	f := newFake(t)
	f.rateLimited = true
	var nodes []map[string]any
	for i := range 20 {
		nodes = append(nodes, repoNode(fmt.Sprintf("R_%02d", i), fmt.Sprintf("me/r%02d", i), nil))
	}
	f.repoPages = map[string]map[string]any{"": repoPage(false, "", nodes...)}

	_, err := run(t, f, collect.Options{Traffic: true, Concurrency: 1})
	var rl *github.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want *github.RateLimitError", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, must not be a bare cancellation", err)
	}
	if got := f.restCalls.Load(); got != 1 {
		t.Fatalf("REST calls = %d, want 1", got)
	}
}

const secretRepo = "top-secret-project"

func leakHandler(rest func(w http.ResponseWriter)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/graphql") {
			json.NewEncoder(w).Encode(map[string]any{"data": repoPage(false, "", repoNode("R_1", "alice/"+secretRepo, nil))})
			return
		}
		rest(w)
	})
}

func collectLeak(t *testing.T, h http.Handler, opts collect.Options) (snapshot.Snapshot, error) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	opts.Token = "tok"
	if opts.GraphQLURL == "" {
		opts.GraphQLURL = srv.URL + "/graphql"
	} else {
		opts.GraphQLURL = srv.URL + opts.GraphQLURL
	}
	opts.RESTURL = srv.URL + "/"
	opts.HTTPClient = srv.Client()
	return collect.Collect(t.Context(), opts)
}

func assertNoRepoName(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, secretRepo) || strings.Contains(text, "alice/") {
		t.Fatalf("repository name leaked: %q", text)
	}
}

func TestCollectErrorsCarryNoRepositoryName(t *testing.T) {
	tests := []struct {
		name  string
		rest  func(w http.ResponseWriter)
		check func(t *testing.T, err error)
	}{
		{
			name: "secondary rate limit",
			rest: func(w http.ResponseWriter) {
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"message":"You have exceeded a secondary rate limit","documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`)
			},
			check: func(t *testing.T, err error) {
				var abuse *github.AbuseRateLimitError
				if !errors.As(err, &abuse) {
					t.Fatalf("err = %v, want *github.AbuseRateLimitError", err)
				}
				if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "secondary rate limit") {
					t.Fatalf("err lost its detail: %v", err)
				}
			},
		},
		{
			name: "primary rate limit",
			rest: func(w http.ResponseWriter) {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
			},
			check: func(t *testing.T, err error) {
				var rl *github.RateLimitError
				if !errors.As(err, &rl) {
					t.Fatalf("err = %v, want *github.RateLimitError", err)
				}
				if !strings.Contains(err.Error(), "resets at") {
					t.Fatalf("err lost the reset time: %v", err)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collectLeak(t, leakHandler(tc.rest), collect.Options{Traffic: true})
			if err == nil {
				t.Fatal("want an error")
			}
			assertNoRepoName(t, err.Error())
			tc.check(t, err)
		})
	}
}

func TestCollectTrafficServerErrorMessageCarriesNoRepositoryName(t *testing.T) {
	h := leakHandler(func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"boom"}`)
	})
	snap, err := collectLeak(t, h, collect.Options{Traffic: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Stage != "traffic" || snap.Errors[0].Repo != "alice/"+secretRepo {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	assertNoRepoName(t, snap.Errors[0].Message)
	if !strings.Contains(snap.Errors[0].Message, "500") {
		t.Fatalf("message lost the status: %q", snap.Errors[0].Message)
	}
}

func TestCollectGraphQLFailureCarriesNoRepositoryName(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/graphql") {
			panic(http.ErrAbortHandler)
		}
	})
	_, err := collectLeak(t, h, collect.Options{GraphQLURL: "/graphql/alice/" + secretRepo})
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoRepoName(t, err.Error())

	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"boom"}`)
	})
	_, err = collectLeak(t, h, collect.Options{GraphQLURL: "/graphql/alice/" + secretRepo})
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoRepoName(t, err.Error())
}

func langBytes(r snapshot.Repo) map[string]int64 {
	out := map[string]int64{}
	for _, l := range r.Languages {
		out[l.Name] += l.Bytes
	}
	return out
}

func repoByName(t *testing.T, s snapshot.Snapshot, name string) snapshot.Repo {
	t.Helper()
	for _, r := range s.Repos {
		if r.NameWithOwner == name {
			return r
		}
	}
	t.Fatalf("repository %s not collected", name)
	return snapshot.Repo{}
}

var lurLanguage = []config.CustomLanguage{{Name: "Lur", Extensions: []string{".lur"}}}

func TestCollectCustomLanguagesSumsMatchingFiles(t *testing.T) {
	f := newFake(t)
	f.trees = map[string]map[string]any{
		"me/a|main": treePage(false,
			blobEntry("src/a.lur", 100),
			blobEntry("b.LUR", 50),
			blobEntry("main.go", 7),
			map[string]any{"path": "dir.lur", "type": "tree", "sha": "d"},
		),
		"me/b|main":  treePage(false, blobEntry("main.go", 7)),
		"me/c|main":  treePage(false),
		"org/z|main": treePage(false, blobEntry("x.lur", 5)),
	}
	snap, err := run(t, f, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Errors) != 0 {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	if got := langBytes(repoByName(t, snap, "me/a")); got["Lur"] != 150 || got["Go"] != 1000 || len(got) != 2 {
		t.Fatalf("me/a languages = %v", got)
	}
	if got := langBytes(repoByName(t, snap, "me/b")); len(got) != 1 {
		t.Fatalf("me/b languages = %v", got)
	}
	if got := langBytes(repoByName(t, snap, "org/z")); got["Lur"] != 5 {
		t.Fatalf("org/z languages = %v", got)
	}
	if got := f.treeCalls.Load(); got != 4 {
		t.Fatalf("tree calls = %d, want 4", got)
	}
}

func TestCollectCustomLanguageAddsToExistingEntry(t *testing.T) {
	f := newFake(t)
	f.trees = map[string]map[string]any{
		"me/a|main":  treePage(false, blobEntry("gen.go", 30)),
		"me/b|main":  treePage(false),
		"me/c|main":  treePage(false),
		"org/z|main": treePage(false),
	}
	langs := []config.CustomLanguage{{Name: "Go", Extensions: []string{".go"}}}
	snap, err := run(t, f, collect.Options{CustomLanguages: langs})
	if err != nil {
		t.Fatal(err)
	}
	a := repoByName(t, snap, "me/a")
	if len(a.Languages) != 1 || a.Languages[0].Name != "Go" || a.Languages[0].Bytes != 1030 {
		t.Fatalf("me/a languages = %+v", a.Languages)
	}
}

func TestCollectCustomLanguagesHonourGitattributes(t *testing.T) {
	f := newFake(t)
	f.trees = map[string]map[string]any{
		"me/a|main": treePage(false,
			blobEntry(".gitattributes", 1),
			blobEntry("keep.lur", 10),
			blobEntry("vendor/v.lur", 20),
			blobEntry("docs/deep/d.lur", 40),
			blobEntry("gen.lur", 80),
			blobEntry("src/restored.lur", 160),
		),
		"me/b|main":  treePage(false),
		"me/c|main":  treePage(false),
		"org/z|main": treePage(false),
	}
	f.blobs = map[string]string{
		"sha-.gitattributes": "# comment\nvendor/** linguist-vendored\ndocs/** linguist-documentation=true\n/gen.lur linguist-generated\nsrc/*.lur linguist-vendored\nsrc/*.lur -linguist-vendored\n",
	}
	snap, err := run(t, f, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if got := langBytes(repoByName(t, snap, "me/a"))["Lur"]; got != 10+160 {
		t.Fatalf("Lur bytes = %d, want %d", got, 10+160)
	}
}

func TestCollectCustomLanguagesWithoutGitattributesCountsEverything(t *testing.T) {
	f := newFake(t)
	f.trees = map[string]map[string]any{
		"me/a|main":  treePage(false, blobEntry("vendor/v.lur", 20), blobEntry("a.lur", 1)),
		"me/b|main":  treePage(false),
		"me/c|main":  treePage(false),
		"org/z|main": treePage(false),
	}
	snap, err := run(t, f, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if got := langBytes(repoByName(t, snap, "me/a"))["Lur"]; got != 21 {
		t.Fatalf("Lur bytes = %d, want 21", got)
	}
}

func TestCollectWithoutCustomLanguagesMakesNoTreeCall(t *testing.T) {
	f := newFake(t)
	snap, err := run(t, f, collect.Options{Traffic: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.treeCalls.Load(); n != 0 {
		t.Fatalf("tree calls = %d", n)
	}
	if got := langBytes(repoByName(t, snap, "me/a")); len(got) != 1 {
		t.Fatalf("languages = %v", got)
	}
}

func TestCollectCustomLanguagesSkipsRepositoryWithoutDefaultBranch(t *testing.T) {
	f := newFake(t)
	empty := repoNode("R_1", "me/empty", nil)
	delete(empty, "defaultBranchRef")
	f.repoPages = map[string]map[string]any{"": repoPage(false, "", empty)}
	snap, err := run(t, f, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.treeCalls.Load(); n != 0 || len(snap.Errors) != 0 {
		t.Fatalf("tree calls = %d, errors = %+v", n, snap.Errors)
	}
}

func TestCollectCustomLanguagesTruncatedTreeIsPartial(t *testing.T) {
	f := newFake(t)
	f.trees = map[string]map[string]any{
		"me/a|main":  treePage(true, blobEntry("a.lur", 100)),
		"me/b|main":  treePage(false, blobEntry("b.lur", 9)),
		"me/c|main":  treePage(false),
		"org/z|main": treePage(false),
	}
	snap, err := run(t, f, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Repo != "me/a" || snap.Errors[0].Stage != "custom-languages" {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	if strings.Contains(snap.Errors[0].Message, "me/") || !strings.Contains(snap.Errors[0].Message, "truncated") {
		t.Fatalf("message = %q", snap.Errors[0].Message)
	}
	if got := langBytes(repoByName(t, snap, "me/a")); got["Lur"] != 0 || got["Go"] != 1000 {
		t.Fatalf("me/a languages = %v, want only the GitHub ones", got)
	}
	if got := langBytes(repoByName(t, snap, "me/b")); got["Lur"] != 9 {
		t.Fatalf("me/b languages = %v", got)
	}
}

func TestCollectCustomLanguagesErrorsCarryNoRepositoryName(t *testing.T) {
	h := leakHandler(func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"boom"}`)
	})
	snap, err := collectLeak(t, h, collect.Options{CustomLanguages: lurLanguage})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Stage != "custom-languages" || snap.Errors[0].Repo != "alice/"+secretRepo {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	assertNoRepoName(t, snap.Errors[0].Message)
	if !strings.Contains(snap.Errors[0].Message, "500") {
		t.Fatalf("message lost the status: %q", snap.Errors[0].Message)
	}
}

func TestCollectCustomLanguagesRateLimitIsFatal(t *testing.T) {
	h := leakHandler(func(w http.ResponseWriter) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
	})
	_, err := collectLeak(t, h, collect.Options{CustomLanguages: lurLanguage})
	var rl *github.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want *github.RateLimitError", err)
	}
	assertNoRepoName(t, err.Error())
}
