package honey

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	toolpb "github.com/chainreactors/cyber/aop/tool"
	traffic "github.com/chainreactors/cyber/aop/traffic"
	coreevents "github.com/chainreactors/cyber/core/events"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/telemetry"
	"github.com/chainreactors/utils/parsers"
	"google.golang.org/protobuf/types/known/anypb"
)

// maxBody bounds how much of a captured HTTP response body is matched. Flow
// events carry the hydrated body (up to the proxy's own body budget), and the
// signatures target short fragments near the top of a page; evaluating a
// bounded prefix keeps per-event cost flat without changing a hit that the
// full body would have produced for these signatures.
const maxBody = 64 << 10

// maxEvidence bounds one observed value carried in a sidecar. The evidence is
// for the operator to see which field matched, not a copy of the response.
const maxEvidence = 256

// titlePattern extracts an HTML title from a captured body so a title
// signature can be evaluated from a flow, whose response has no parsed title.
var titlePattern = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// Extension is the honeypot brick. It borrows the shared event stream and
// decorates scan artifact and captured-flow events with a HoneypotVerdict
// sidecar when a signature matches. It owns no service and starts no
// goroutine; Close removes the decoration.
type Extension struct {
	mu     sync.Mutex
	logger telemetry.Logger
	stream *coreevents.Stream
	engine *engine
}

var _ extension.Extension = (*Extension)(nil)

// New builds the brick with the embedded signature library. The library is
// compiled in; there is no instance-editable copy.
func New() *Extension {
	return &Extension{engine: newEngine(parseSignatures(embeddedSignatures))}
}

// Load borrows the stream and logger and registers the assessment hook.
func (e *Extension) Load(scope *extension.Scope) error {
	logger, err := extension.Use[telemetry.Logger](scope)
	if err != nil {
		return err
	}
	stream, err := extension.Use[*coreevents.Stream](scope)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stream != nil {
		return fmt.Errorf("honeypot is already loaded")
	}
	e.logger, e.stream = logger, stream
	stream.SetDecorator(e.decorate)
	return nil
}

// Close removes the decoration. Publish copies the decorator before calling
// it, so an in-flight event may still finish its assessment; the decorator
// only reads the logger and the embedded library.
func (e *Extension) Close(context.Context) error {
	e.mu.Lock()
	stream := e.stream
	e.stream = nil
	e.mu.Unlock()
	if stream != nil {
		stream.SetDecorator(nil)
	}
	return nil
}

// decorate attaches one verdict sidecar to the event when an observable
// signature matches. It never replaces the event's payload and never publishes.
// The stream documents that a decorator owns its panic handling, so a defect
// here cannot take down event publication.
func (e *Extension) decorate(event *aop.Event) {
	defer func() {
		if recovered := recover(); recovered != nil {
			e.logger.Warnf("honeypot: decorator panicked: %v", recovered)
		}
	}()
	sidecar, err := e.sidecarFor(event)
	if err != nil {
		e.logger.Warnf("honeypot: %v", err)
		return
	}
	if sidecar != nil {
		event.Extensions = append(event.Extensions, sidecar)
	}
}

// sidecarFor evaluates one event. A nil sidecar with a nil error means the
// event is not an observation this brick understands (or has no usable input).
func (e *Extension) sidecarFor(event *aop.Event) (*anypb.Any, error) {
	payload := event.GetExtension()
	if payload == nil {
		return nil, nil
	}
	switch {
	case payload.MessageIs(new(toolpb.Artifact)):
		artifact := new(toolpb.Artifact)
		if err := payload.UnmarshalTo(artifact); err != nil {
			return nil, fmt.Errorf("decode artifact: %w", err)
		}
		return e.artifactVerdict(artifact)
	case payload.MessageIs(new(traffic.Flow)):
		flow := new(traffic.Flow)
		if err := payload.UnmarshalTo(flow); err != nil {
			return nil, fmt.Errorf("decode flow: %w", err)
		}
		return e.flowVerdict(flow), nil
	}
	return nil, nil
}

// artifactVerdict evaluates the scanner-native artifact events: gogo service
// records and spray web records. Other tools and kinds carry no signature
// input.
func (e *Extension) artifactVerdict(artifact *toolpb.Artifact) (*anypb.Any, error) {
	target := artifact.GetTarget()
	if target == "" || len(artifact.GetData()) == 0 {
		return nil, nil
	}
	switch {
	case artifact.GetTool() == "gogo" && artifact.GetKind() == toolpb.ArtifactKindService:
		var result parsers.GOGOResult
		if err := json.Unmarshal(artifact.GetData(), &result); err != nil {
			return nil, fmt.Errorf("decode gogo artifact: %w", err)
		}
		return e.buildVerdict(target, "gogo", gogoView(&result)), nil
	case artifact.GetTool() == "spray" && artifact.GetKind() == toolpb.ArtifactKindWeb:
		var result parsers.SprayResult
		if err := json.Unmarshal(artifact.GetData(), &result); err != nil {
			return nil, fmt.Errorf("decode spray artifact: %w", err)
		}
		return e.buildVerdict(target, "spray", ServiceView{
			Port: urlPort(result.UrlString), Title: result.Title,
		}), nil
	default:
		return nil, nil
	}
}

// gogoView maps a gogo result onto the fields the signatures know. For an
// HTTP service, the Server header gogo stored in Midware is the banner and
// Title is the parsed page title. For any other service gogo keeps the first
// bytes of the socket response in Title; that prefix is the only banner
// fragment that crosses the artifact boundary, so it is evaluated as one —
// longer signatures simply cannot match it. TLS certificate subject and
// issuer never reach the artifact (Host holds DNS names only), so those
// fields stay empty rather than being guessed.
func gogoView(result *parsers.GOGOResult) ServiceView {
	view := ServiceView{Port: atoi(result.Port)}
	if result.IsHttp() {
		view.Banner = result.Midware
		view.Title = result.Title
	} else {
		view.Banner = result.Title
	}
	return view
}

// flowVerdict evaluates a captured HTTP exchange: port and target come from
// the request URL, the banner from the response Server header, and the title
// and body from the response bytes. Certificate fields stay empty: the flow
// message carries no peer certificate.
func (e *Extension) flowVerdict(flow *traffic.Flow) *anypb.Any {
	request := flow.GetRequest()
	response := flow.GetResponse()
	if request.GetUrl() == "" || response == nil {
		return nil
	}
	view := ServiceView{Port: urlPort(request.GetUrl())}
	for _, header := range response.GetHeaders() {
		if strings.EqualFold(header.GetName(), "server") {
			view.Banner = header.GetValue()
			break
		}
	}
	body := response.GetBody()
	if len(body) > maxBody {
		body = body[:maxBody]
	}
	view.Body = string(body)
	if len(body) > 0 {
		view.Title = titleOf(body)
	}
	if view.Banner == "" && view.Title == "" && view.Body == "" {
		return nil
	}
	return e.buildVerdict(request.GetUrl(), "http", view)
}

// buildVerdict runs the signature library over one view and encodes the
// assessment. No match produces no sidecar: the brick reports an observation,
// never a default verdict.
func (e *Extension) buildVerdict(target, tool string, view ServiceView) *anypb.Any {
	if target == "" {
		return nil
	}
	if e.engine == nil {
		return nil
	}
	score, hits := e.engine.evaluate(view)
	verdict := payloads.HoneypotVerdict{Target: target, Tool: tool, Score: score}
	for _, hit := range hits {
		item := payloads.HoneypotHit{
			ID: hit.Signature.Name, Name: hit.Signature.Product,
			Confidence: hit.Signature.Confidence,
		}
		for _, match := range hit.Matches {
			item.Matches = append(item.Matches, payloads.HoneypotMatch{
				Field: match.Field, Pattern: match.Pattern, Value: clip(match.Value),
			})
		}
		verdict.Hits = append(verdict.Hits, item)
	}
	if !verdict.Valid() {
		return nil
	}
	return payloads.HoneypotVerdictExtension(verdict)
}

// titleOf extracts the page title from a bounded body. An absent title is
// empty, not an error: the body still evaluates.
func titleOf(body []byte) string {
	match := titlePattern.FindSubmatch(body)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(string(match[1]))
}

func atoi(value string) int {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0
	}
	return number
}

// urlPort returns the port a URL names, falling back to the scheme default.
func urlPort(raw string) int {
	parsed, err := url.Parse(raw)
	if err != nil {
		return 0
	}
	if port := parsed.Port(); port != "" {
		return atoi(port)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		return 80
	case "https":
		return 443
	}
	return 0
}

// clip bounds an observed value and keeps it valid UTF-8.
func clip(value string) string {
	if len(value) <= maxEvidence {
		return value
	}
	value = value[:maxEvidence]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
