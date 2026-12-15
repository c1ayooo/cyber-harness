package spray

import (
	"fmt"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/tools/scan/engine"
	"github.com/chainreactors/sdk/spray"
)

func NewCommand(engines *engine.Set, logger telemetry.Logger, proxy string, events aop.EventPublisher) (coretool.Command, error) {
	if engines == nil || engines.Current() == nil || engines.Current().Spray == nil {
		return coretool.Command{}, fmt.Errorf("spray engine is unavailable")
	}
	// The engine is taken from the set per run, so a reloaded generation is
	// used from its next run on. 4z
	impl := NewFrom(func() (*spray.Engine, func()) {
		e := engines.Acquire()
		if e == nil {
			return nil, func() {}
		}
		return e.Spray, func() { engines.Release(e) }
	}).WithLogger(logger).WithProxy(proxy).WithEvents(events)
	return coretool.Command{
		Name: impl.Name(), Usage: impl.Usage(), QuickReference: impl.QuickReference(),
		DescriptionPath: "cyber://skills/cyber/okf/easm/spray.md",
		Run:             impl.Run,
	}, nil
}
