package zombie

import (
	"fmt"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/tools/scan/engine"
	sdkzombie "github.com/chainreactors/sdk/zombie"
)

func NewCommand(engines *engine.Set, logger telemetry.Logger, proxy string, events aop.EventPublisher) (coretool.Command, error) {
	if engines == nil || engines.Current() == nil || engines.Current().Zombie == nil {
		return coretool.Command{}, fmt.Errorf("zombie engine is unavailable")
	}
	impl := NewFrom(func() (*sdkzombie.Engine, func()) {
		e := engines.Acquire()
		if e == nil {
			return nil, func() {}
		}
		return e.Zombie, func() { engines.Release(e) }
	}).WithLogger(logger).WithProxy(proxy).WithEvents(events)
	return coretool.Command{
		Name: impl.Name(), Usage: impl.Usage(), QuickReference: impl.QuickReference(),
		DescriptionPath: "cyber://skills/cyber/okf/easm/zombie.md",
		Run:             impl.Run,
	}, nil
}
