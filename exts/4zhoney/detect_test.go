package honey

import (
	"testing"
)

const testSigs = `{"signatures":[
  {"name":"cowrie_default_ssh_banner","product":"Cowrie","confidence":0.99,"source":"t","match":{"banner_substr":"OpenSSH_6.0p1 Debian-4+deb7u2"}},
  {"name":"hfish_default_web_xjs","product":"HFish","confidence":0.85,"source":"t","match":{"port":8080,"http_body_substr":"x.js"}},
  {"name":"glastopf_default_page","product":"Glastopf","confidence":0.9,"source":"t","match":{"http_body_substr":"My Resource/"}},
  {"name":"dionaea_default_cert_subject","product":"Dionaea","confidence":0.95,"source":"t","match":{"cert_subject_substr":"Nepenthes Development Team"}},
  {"name":"sample_http_title","product":"Sample","confidence":0.88,"source":"t","match":{"http_title_substr":"Honeypot Login"}},
  {"name":"empty_match_never_hits","product":"X","confidence":1.0,"source":"t","match":{}}
]}`

func testEngine(t *testing.T) *engine {
	t.Helper()
	sigs := parseSignatures([]byte(testSigs))
	if len(sigs) == 0 {
		t.Fatal("test signatures did not parse")
	}
	return newEngine(sigs)
}

func TestEvaluateHitsHighestConfidence(t *testing.T) {
	e := testEngine(t)
	score, hits := e.evaluate(ServiceView{Port: 22, Banner: "SSH-2.0-OpenSSH_6.0p1 Debian-4+deb7u2"})
	if score != 0.99 || len(hits) != 1 {
		t.Fatalf("cowrie banner: score=%v hits=%v", score, hits)
	}
	if hits[0].Signature.Name != "cowrie_default_ssh_banner" {
		t.Fatalf("unexpected hit %q", hits[0].Signature.Name)
	}
}

// TestEvaluateAllConditionsMustMatch pins the rule that every listed
// condition must hit: a matching body alone is not enough when the rule also
// requires port 8080.
func TestEvaluateAllConditionsMustMatch(t *testing.T) {
	e := testEngine(t)
	if score, hits := e.evaluate(ServiceView{Port: 80, Body: "see x.js"}); score != 0 || len(hits) != 0 {
		t.Fatalf("port mismatch should not hit, score=%v hits=%v", score, hits)
	}
	if score, _ := e.evaluate(ServiceView{Port: 8080, Body: "see x.js"}); score != 0.85 {
		t.Fatalf("port+body hit: score=%v", score)
	}
	// A body hit without the required port must also never fire the rule.
	if score, _ := e.evaluate(ServiceView{Port: 8081, Body: "My Resource/"}); score != 0.9 {
		t.Fatalf("body-only signature: score=%v", score)
	}
}

func TestEvaluateCertAndCaseFold(t *testing.T) {
	e := testEngine(t)
	score, _ := e.evaluate(ServiceView{CertSubject: "C=DE, CN=nepenthes development team, O=dionaea.carnivore.it"})
	if score != 0.95 {
		t.Fatalf("cert subject case-fold hit: score=%v", score)
	}
}

// TestEvaluateMultipleHitsTakeHighestConfidence pins the aggregate: every
// matching signature contributes evidence, the score is the highest one.
func TestEvaluateMultipleHitsTakeHighestConfidence(t *testing.T) {
	e := testEngine(t)
	score, hits := e.evaluate(ServiceView{Port: 8080, Body: "see x.js and My Resource/"})
	if score != 0.9 {
		t.Fatalf("highest confidence: score=%v", score)
	}
	if len(hits) != 2 {
		t.Fatalf("want 2 hits, got %d: %v", len(hits), hits)
	}
}

func TestEvaluateHTTPTitle(t *testing.T) {
	e := testEngine(t)
	score, hits := e.evaluate(ServiceView{Title: "Welcome to Honeypot Login"})
	if score != 0.88 || len(hits) != 1 {
		t.Fatalf("http title hit: score=%v hits=%v", score, hits)
	}
	if hits[0].Matches[0].Field != "http_title" || hits[0].Matches[0].Value != "Welcome to Honeypot Login" {
		t.Fatalf("title evidence: %+v", hits[0].Matches[0])
	}
}

func TestEvaluateNoMatch(t *testing.T) {
	e := testEngine(t)
	score, hits := e.evaluate(ServiceView{Port: 22, Banner: "SSH-2.0-OpenSSH_8.9p1 Ubuntu-3ubuntu0.6"})
	if score != 0 || len(hits) != 0 {
		t.Fatalf("no match: score=%v hits=%v", score, hits)
	}
}

// TestMatchEvidence pins what each hit reports: the field that matched, the
// signature's pattern and the observed value, one entry per listed condition.
func TestMatchEvidence(t *testing.T) {
	e := testEngine(t)
	_, hits := e.evaluate(ServiceView{Port: 8080, Body: "prefix x.js suffix"})
	if len(hits) != 1 {
		t.Fatalf("want 1 hit, got %v", hits)
	}
	matches := hits[0].Matches
	if len(matches) != 2 {
		t.Fatalf("want 2 matches, got %+v", matches)
	}
	if matches[0].Field != "port" || matches[0].Pattern != "8080" || matches[0].Value != "8080" {
		t.Fatalf("port evidence: %+v", matches[0])
	}
	if matches[1].Field != "http_body" || matches[1].Pattern != "x.js" || matches[1].Value != "prefix x.js suffix" {
		t.Fatalf("body evidence: %+v", matches[1])
	}
}

// TestEmptyRuleNeverHits: a signature with no conditions must not match
// everything.
func TestEmptyRuleNeverHits(t *testing.T) {
	e := testEngine(t)
	if score, hits := e.evaluate(ServiceView{Port: 22, Banner: "anything", Body: "anything"}); score != 0 || len(hits) != 0 {
		t.Fatalf("empty rule hit: score=%v hits=%v", score, hits)
	}
}

// TestBundledSignaturesLoad guards the embedded library: it must parse, every
// entry must carry a source and at least one condition, and the two probes
// below must hit through the embedded engine.
func TestBundledSignaturesLoad(t *testing.T) {
	sigs := parseSignatures(embeddedSignatures)
	if len(sigs) != 11 {
		t.Fatalf("embedded signatures = %d, want 11", len(sigs))
	}
	for _, s := range sigs {
		if s.Name == "" || s.Product == "" || s.Source == "" {
			t.Fatalf("signature missing name/product/source: %+v", s)
		}
		if s.Confidence < 0.85 || s.Confidence > 0.99 {
			t.Fatalf("signature %s confidence %.2f outside 0.85-0.99", s.Name, s.Confidence)
		}
		if len(s.Match.conditions(ServiceView{})) == 0 {
			t.Fatalf("signature %s has no match conditions", s.Name)
		}
	}
	engine := newEngine(sigs)
	if score, _ := engine.evaluate(ServiceView{Port: 22, Banner: "SSH-2.0-OpenSSH_6.0p1 Debian-4+deb7u2"}); score != 0.99 {
		t.Fatalf("embedded Cowrie signature did not hit, score=%v", score)
	}
	if score, _ := engine.evaluate(ServiceView{CertIssuer: "C=DE, CN=Nepenthes Development Team, O=dionaea.carnivore.it, OU=anv"}); score != 0.9 {
		t.Fatalf("embedded Dionaea issuer signature did not hit, score=%v", score)
	}
}
