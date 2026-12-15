package neutron

import (
	"fmt"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/cyber/tools/scan/engine"
	sdkneutron "github.com/chainreactors/sdk/neutron"
	"github.com/chainreactors/sdk/pkg/association"
)

func NewCommand(engines *engine.Set, logger telemetry.Logger, proxy string, events aop.EventPublisher) (coretool.Command, error) {
	if engines == nil || engines.Current() == nil || engines.Current().Neutron == nil {
		return coretool.Command{}, fmt.Errorf("neutron engine is unavailable")
	}
	impl := NewFrom(func() (*sdkneutron.Engine, *association.Index, func()) {
		e := engines.Acquire()
		if e == nil {
			return nil, nil, func() {}
		}
		return e.Neutron, e.Index, func() { engines.Release(e) }
	}).WithLogger(logger).WithProxy(proxy).WithEvents(events)
	return coretool.Command{
		Name: impl.Name(), Usage: impl.Usage(), QuickReference: impl.QuickReference(),
		DescriptionPath: "cyber://skills/cyber/okf/easm/neutron.md",
		Run:             impl.Run,
	}, nil
}
