package ado

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAddAndRemoveReviewerArguments(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"reviewer": `[]`}}
	c := NewClient(f, "https://dev.azure.com/o", "Demo") // the project is not passed: these commands take none
	pr := PR{ID: 7}
	if err := c.AddReviewer(context.Background(), pr, "id-1", true); err != nil {
		t.Fatal(err)
	}
	if err := c.AddReviewer(context.Background(), pr, "a@b.de", false); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveReviewer(context.Background(), pr, "id-2"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"repos pr reviewer add --id 7 --reviewers id-1 --required true --org https://dev.azure.com/o",
		"repos pr reviewer add --id 7 --reviewers a@b.de --required false --org https://dev.azure.com/o",
		"repos pr reviewer remove --id 7 --reviewers id-2 --org https://dev.azure.com/o",
	}
	for i, w := range want {
		if f.calls[i] != w {
			t.Errorf("call %d = %q, want %q", i, f.calls[i], w)
		}
	}

	failing := &fakeRunner{errs: map[string]error{"reviewer": errors.New("denied")}}
	cf := NewClient(failing, "", "")
	if cf.AddReviewer(context.Background(), pr, "x", false) == nil || cf.RemoveReviewer(context.Background(), pr, "x") == nil {
		t.Fatal("errors must be returned")
	}
	if _, err := cf.Reviewers(context.Background(), pr); err == nil {
		t.Fatal("list error expected")
	}
}

func TestReviewersParsesTheListOutput(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"reviewer list --id 7": `[
	 {"displayName":"Beispiel, K","uniqueName":"beispiel@x.de","id":"g1","vote":10,"isRequired":true},
	 {"displayName":"Wald, E","uniqueName":"wald@x.de","id":"g2","vote":0,"isRequired":null},
	 {"displayName":"Team","uniqueName":"vstfs:///x","id":"g3","vote":0,"isContainer":true}]`}}
	got, err := NewClient(f, "", "").Reviewers(context.Background(), PR{ID: 7})
	if err != nil || len(got) != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !got[0].IsRequired || got[0].Vote != VoteApproved || got[0].ID != "g1" || got[1].IsRequired || !got[2].IsContainer || got[0].IsContainer {
		t.Fatalf("parsed wrongly: %+v", got)
	}
}

func TestPersonRefPrefersIDThenMailThenName(t *testing.T) {
	for p, want := range map[Person]string{
		{Name: "N", Mail: "m@x.de", ID: "guid"}: "guid",
		{Name: "N", Mail: "m@x.de"}:             "m@x.de",
		{Name: "N"}:                             "N",
	} {
		if got := p.Ref(); got != want {
			t.Errorf("%+v: %q, want %q", p, got, want)
		}
	}
}

func TestOrgURL(t *testing.T) {
	r := Repository{URL: "https://dev.azure.com/contoso/11111111/_apis/git/repositories/2222"}
	if got := r.OrgURL(); got != "https://dev.azure.com/contoso" {
		t.Fatalf("got %q", got)
	}
	for _, url := range []string{"", "https://dev.azure.com/o/p/_git/r", "org/p/_apis/x", "https://host/_apis/x"} {
		if got := (Repository{URL: url}).OrgURL(); got != "" {
			t.Errorf("%q: got %q, want empty", url, got)
		}
	}
}

const peopleJSON = `{"results":[{"identities":[
 {"displayName":"Beispiel, Konstanze","mail":"beispiel@contoso.example","entityType":"User","localId":"33333333"},
 {"displayName":"Konstantin Groß","mail":"konstantin.gross@fabrikam.example","entityType":"User","localId":null},
 {"displayName":"Konstruktion Team","mail":"","entityType":"Group"}]}]}`

func TestSearchPeople(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"IdentityPicker": peopleJSON}}
	pr := PR{Repository: Repository{URL: "https://dev.azure.com/contoso/pid/_apis/git/repositories/r"}}
	got, err := NewClient(f, "", "").SearchPeople(context.Background(), pr, "  Konst ")
	if err != nil {
		t.Fatal(err)
	}
	want := []Person{
		{Name: "Beispiel, Konstanze", Mail: "beispiel@contoso.example", ID: "33333333"},
		{Name: "Konstantin Groß", Mail: "konstantin.gross@fabrikam.example"},
		{Name: "Konstruktion Team", Group: true},
	}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("got %+v", got)
	}

	call := f.calls[0]
	for _, w := range []string{"rest --method post", "--resource 499b84ac-1321-427f-aa17-267ca6975798",
		"--url https://dev.azure.com/contoso/_apis/IdentityPicker/Identities?api-version=7.1-preview.1", "--headers Content-Type=application/json"} {
		if !strings.Contains(call, w) {
			t.Errorf("missing %q in %s", w, call)
		}
	}
	var body struct {
		Query         string   `json:"query"`
		IdentityTypes []string `json:"identityTypes"`
	}
	if i := strings.Index(call, "--body "); i < 0 || json.Unmarshal([]byte(call[i+len("--body "):]), &body) != nil ||
		body.Query != "Konst" || len(body.IdentityTypes) != 2 {
		t.Fatalf("body wrong or missing: %s", call)
	}
}

func TestSearchPeopleUsesTheConfiguredOrgAndRejectsBadQueries(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"IdentityPicker": `{"results":[]}`}}
	c := NewClient(f, "https://dev.azure.com/cfg/", "")
	if got, err := c.SearchPeople(context.Background(), PR{}, "ab"); err != nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	if !strings.Contains(f.calls[0], "--url https://dev.azure.com/cfg/_apis/IdentityPicker") {
		t.Fatalf("the configured org should be used without a doubled slash: %s", f.calls[0])
	}

	for _, q := range []string{"", " a ", "é"} {
		if _, err := c.SearchPeople(context.Background(), PR{}, q); err == nil || !strings.Contains(err.Error(), "at least 2") {
			t.Errorf("%q: %v", q, err)
		}
	}
	if len(f.calls) != 1 {
		t.Fatalf("short queries must not call az: %v", f.calls)
	}
	if _, err := NewClient(f, "", "").SearchPeople(context.Background(), PR{}, "abc"); err == nil || !strings.Contains(err.Error(), "organization URL") {
		t.Fatalf("no org known: %v", err)
	}
	bad := &fakeRunner{errs: map[string]error{"IdentityPicker": errors.New("offline")}}
	if _, err := NewClient(bad, "https://dev.azure.com/o", "").SearchPeople(context.Background(), PR{}, "abc"); err == nil {
		t.Fatal("az errors must be returned")
	}
}
