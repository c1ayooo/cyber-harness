package assembly

import (
	"github.com/chainreactors/cyber/core/extension"
	rulesext "github.com/chainreactors/cyber/exts/4zrules"
	rulescmd "github.com/chainreactors/cyber/exts/4zrulescmd"
	rulessync "github.com/chainreactors/cyber/exts/4zrulesync"
	"github.com/chainreactors/cyber/exts/gateway"
	protonext "github.com/chainreactors/cyber/exts/proton"
	scannerext "github.com/chainreactors/cyber/exts/scanner"
	"github.com/chainreactors/cyber/tools/katana"
)

func Engines(input EnginesInput, workDir string) ([]extension.Extension, []gateway.Kind) {
	if input.SkipEngines {
		return nil, nil
	}
	input.Scanner.Crawler = katana.Crawl
	discovery, feature := Discovery(input)
	extensions := []extension.Extension{
		scannerext.New(input.Scanner, workDir),
		rulesext.New(input.Rules),
		rulessync.New(),
		rulescmd.New(),
		protonext.New(protonext.Config{Directory: workDir}),
	}
	extensions = append(extensions, discovery...)
	var bindings []gateway.Kind
	if feature != nil {
		bindings = feature.Gateway(input.Recon.Service)
	}
	return extensions, bindings
}
