package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/chainreactors/cyber/core/telemetry"
	"github.com/chainreactors/cyber/core/truncate"
	"github.com/chainreactors/cyber/tools/resources"
	"github.com/chainreactors/fingers/alias"
	fingersLib "github.com/chainreactors/fingers/fingers"
	sdkfingers "github.com/chainreactors/sdk/fingers"
	"github.com/chainreactors/sdk/gogo"
	"github.com/chainreactors/sdk/neutron"
	"github.com/chainreactors/sdk/pkg/association"
	"github.com/chainreactors/sdk/spray"
	sdkzombie "github.com/chainreactors/sdk/zombie"
	"sync"
)

// Engines is one generation of the scanner engines, built from one rule set.
// A reload builds a new generation; the users of the old one keep it until
// they are done, so a scan in flight finishes on the rules it started with.
type Engines struct {
	Fingers   *sdkfingers.Engine
	Gogo      *gogo.Engine
	Spray     *spray.Engine
	Neutron   *neutron.Engine
	Zombie    *sdkzombie.Engine
	Index     *association.Index
	Resources *resources.Set
}

func (e *Engines) Close() {
	if e == nil {
		return
	}
	if e.Fingers != nil {
		e.Fingers.Close()
	}
	if e.Gogo != nil {
		e.Gogo.Close()
	}
	if e.Spray != nil {
		e.Spray.Close()
	}
	if e.Neutron != nil {
		e.Neutron.Close()
	}
	if e.Zombie != nil {
		e.Zombie.Close()
	}
}

// Set is the scanner engines of one node: the current generation and the
// means to hold on to it while it is replaced. A caller takes a generation
// with Acquire and gives it back with Release; Swap installs a new one and
// closes the old as soon as its last holder has let go. 4z
type Set struct {
	mu     sync.Mutex
	cur    *Engines
	held   map[*Engines]int
	closed bool
}

// NewSet makes a set whose current generation is e; nil means none yet.
func NewSet(e *Engines) *Set {
	return &Set{cur: e, held: map[*Engines]int{}}
}

// Acquire returns the current generation for the caller to use, and holds
// it until the matching Release. Nil when there is none or the set closed.
func (s *Set) Acquire() *Engines {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cur == nil {
		return nil
	}
	s.held[s.cur]++
	return s.cur
}

// Release gives back a generation taken with Acquire. A retired generation
// is closed here, by its last holder.
func (s *Set) Release(e *Engines) {
	if s == nil || e == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held[e] > 0 {
		s.held[e]--
	}
	s.retireLocked(e)
}

// retireLocked closes a generation that is no longer current and that
// nobody holds. The caller holds the lock.
func (s *Set) retireLocked(e *Engines) {
	if e != nil && e != s.cur && s.held[e] == 0 {
		delete(s.held, e)
		e.Close()
	}
}

// Current is the current generation without holding it: for a look, not for
// use across a reload.
func (s *Set) Current() *Engines {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// Swap installs next as the current generation. The previous one is closed
// as soon as nothing holds it; a scan in flight keeps it until it finishes.
// A nil next leaves the node without engines.
func (s *Set) Swap(next *Engines) {
	if s == nil {
		next.Close()
		return
	}
	s.mu.Lock()
	prev := s.cur
	s.cur = next
	s.retireLocked(prev)
	s.mu.Unlock()
}

// Close shuts the set: a generation nobody holds is closed now, one still
// held is closed when its holder releases it.
func (s *Set) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	gens := make([]*Engines, 0, len(s.held)+1)
	if s.cur != nil {
		gens = append(gens, s.cur)
	}
	for e := range s.held {
		if e != s.cur {
			gens = append(gens, e)
		}
	}
	s.cur = nil
	for _, e := range gens {
		s.retireLocked(e)
	}
	s.mu.Unlock()
}

func InitWithOptions(ctx context.Context, opts resources.Options, logger telemetry.Logger) (*Engines, error) {
	if logger == nil {
		logger = telemetry.NopLogger()
	}
	set := &Engines{}

	resourceSet, err := resources.Init(ctx, opts)
	if err != nil {
		return nil, err
	}
	set.Resources = resourceSet
	// 4z: the rule library is a source like cyberhub, so it gets the same
	// startup line, and its rejected files are named.
	if r := resourceSet.RuleDir; r.Fingers+r.POCs > 0 || len(r.Rejected) > 0 {
		logger.Infof("%s", telemetry.StartupOK("rule-library", fmt.Sprintf("%s fingers · %s pocs",
			truncate.FormatNumber(r.Fingers), truncate.FormatNumber(r.POCs))))
		for _, rejected := range r.Rejected {
			logger.Warnf("%s", telemetry.StartupLine("skip", "rule-library", rejected))
		}
	}
	if resourceSet.RemoteEnabled {
		logger.Infof("%s", telemetry.StartupOK("cyberhub", fmt.Sprintf("%s · %s fingers · %s neutron",
			resourceSet.Mode,
			truncate.FormatNumber(resourceSet.RemoteFingers),
			truncate.FormatNumber(resourceSet.RemoteNeutron))))
		if resourceSet.RemoteFingersErr != nil {
			logger.Warnf("%s", telemetry.StartupLine("skip", "cyberhub", fmt.Sprintf("fingers fallback=local reason=%q", resourceSet.RemoteFingersErr)))
		} else if resourceSet.RemoteFingers == 0 {
			logger.Warnf("%s", telemetry.StartupLine("skip", "cyberhub", "fingers fallback=local reason=\"empty\""))
		}
		if resourceSet.RemoteNeutronErr != nil {
			logger.Warnf("%s", telemetry.StartupLine("skip", "cyberhub", fmt.Sprintf("neutron fallback=local reason=%q", resourceSet.RemoteNeutronErr)))
		} else if resourceSet.RemoteNeutron == 0 {
			logger.Warnf("%s", telemetry.StartupLine("skip", "cyberhub", "neutron fallback=local reason=\"empty\""))
		}
	}

	fEngine := resourceSet.Fingers
	if fEngine == nil {
		logger.Warnf("%s", telemetry.StartupLine("skip", "fingers", "no templates"))
	} else if fEngine.Count() > 0 {
		set.Fingers = fEngine
		logger.Infof("%s", telemetry.StartupOK("fingers", truncate.FormatNumber(fEngine.Count())+" templates"))
	} else {
		logger.Warnf("%s", telemetry.StartupLine("skip", "fingers", "no templates"))
		_ = fEngine.Close()
	}

	nEngine := resourceSet.Neutron
	if nEngine != nil && nEngine.Count() > 0 {
		set.Neutron = nEngine
		logger.Infof("%s", telemetry.StartupOK("neutron", truncate.FormatNumber(nEngine.Count())+" templates"))
	} else {
		logger.Warnf("%s", telemetry.StartupLine("skip", "neutron", "no templates"))
		if nEngine != nil {
			_ = nEngine.Close()
		}
	}

	if set.Neutron != nil {
		set.Index = association.NewIndex()
		var fingers fingersLib.Fingers
		var aliases []*alias.Alias
		if set.Fingers != nil {
			fingers = set.Fingers.Fingers()
			aliases = set.Fingers.Aliases()
		}
		set.Index.BuildWithFingers(fingers, aliases, set.Neutron.Get())
		logger.Infof("%s", telemetry.StartupOK("finger-poc", fingerPOCDetail(len(fingers), len(aliases), len(set.Neutron.Get()))))
	}

	gogoConfig := gogo.NewConfig()
	gogoConfig.WithResourceProvider(resourceSet.GogoConfig)
	if set.Fingers != nil {
		gogoConfig.WithFingersEngine(set.Fingers)
	}
	if set.Neutron != nil {
		gogoConfig.WithNeutronEngine(set.Neutron)
	}
	if opts.Proxy != "" {
		gogoConfig.WithProxy(opts.Proxy)
	}
	gogoEngine, err := gogo.NewEngine(gogoConfig)
	if err != nil {
		logger.Warnf("%s", telemetry.StartupLine("fail", "gogo", err.Error()))
	} else {
		set.Gogo = gogoEngine
		logger.Infof("%s", telemetry.StartupOK("gogo", ""))
	}

	sprayConfig := spray.NewConfig()
	sprayConfig.WithResourceProvider(resourceSet.SprayConfig)
	if set.Fingers != nil {
		sprayConfig.WithFingersEngine(set.Fingers)
	}
	if opts.Proxy != "" {
		sprayConfig.WithProxy(opts.Proxy)
	}
	sprayEngine, err := spray.NewEngine(sprayConfig)
	if err != nil {
		logger.Warnf("%s", telemetry.StartupLine("fail", "spray", err.Error()))
	} else {
		set.Spray = sprayEngine
		logger.Infof("%s", telemetry.StartupOK("spray", ""))
	}

	zombieConfig := sdkzombie.NewConfig()
	zombieConfig.WithResourceProvider(resourceSet.ZombieConfig)
	if opts.Proxy != "" {
		zombieConfig.WithProxy(opts.Proxy)
	}
	zombieEngine, err := sdkzombie.NewEngine(zombieConfig)
	if err != nil {
		logger.Warnf("%s", telemetry.StartupLine("fail", "zombie", err.Error()))
	} else {
		set.Zombie = zombieEngine
		logger.Infof("%s", telemetry.StartupOK("zombie", ""))
	}

	return set, nil
}

func fingerPOCDetail(fingers, aliases, templates int) string {
	parts := []string{
		truncate.FormatNumber(fingers) + " fingers",
		truncate.FormatNumber(templates) + " templates",
	}
	if aliases > 0 {
		parts = append(parts, truncate.FormatNumber(aliases)+" aliases")
	}
	return strings.Join(parts, " · ")
}
