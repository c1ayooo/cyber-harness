package rules

import (
	"context"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	"github.com/chainreactors/cyber/tools/scan/engine"
	sdkzombie "github.com/chainreactors/sdk/zombie"
)

// zombiePocForPath is an info.zombie template the neutron plugin runs against
// one path.
func zombiePocForPath(id, service, path string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n  zombie: " + service + "\nhttp:\n  - method: GET\n    path:\n      - \"{{BaseURL}}" + path + "\"\n    matchers:\n      - type: status\n        status:\n          - 200\n"
}

// The scan pipeline's zombie stage runs the SDK engine, which reads the
// library globals without calling pkg.Load(). An apply that changed those
// globals has to hand them over, so the next scan call uses them even though
// no `zombie` command ran in between.
func TestABrickApplyReachesTheZombieSDKPath(t *testing.T) {
	dir := t.TempDir()
	set := engines(t)
	zombieConfig := sdkzombie.NewConfig()
	zombieConfig.WithResourceProvider(set.Resources.ZombieConfig)
	zombieEngine, err := sdkzombie.NewEngine(zombieConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = zombieEngine.Close() })
	set.Zombie = zombieEngine
	if err := zombieEngine.InstallLiveSources(set.Fingers, set.Neutron); err != nil {
		t.Fatal(err)
	}
	brick := New(rulesconfig.Config{Dir: dir})
	load(t,
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		extension.Provided[*engine.Set](set),
		extension.Provided[*hooks.Registry](hooks.New()),
		brick,
	)
	if set.Zombie == nil {
		t.Fatal("the zombie engine is not available")
	}
	recorder := &pocPaths{}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	write(t, dir, "pocs/zombie-sdk.yaml", zombiePocForPath("brick-sdk-poc", "brick-sdk-svc", "/brick-sdk-poc"))
	check(brick)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results, err := engine.ZombieWeakpassStream(ctx, set.Zombie, engine.ZombieOptions{
		Targets:   []sdkzombie.Target{{IP: host, Port: port, Service: "brick-sdk-svc"}},
		Users:     []string{"zombie"},
		Passwords: []string{"zombie"},
		Threads:   1,
		Timeout:   2,
	})
	if err != nil {
		t.Fatalf("ZombieWeakpassStream: %v", err)
	}
	for range results {
	}
	if !recorder.hit("/brick-sdk-poc") {
		t.Fatalf("the SDK zombie path did not see the applied template; requests: %v", recorder.seen())
	}
}
