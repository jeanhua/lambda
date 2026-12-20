// Package all registers every built-in toolchain provider. New providers are
// added here with a single line; the engine discovers optional capabilities by
// type assertion, so no other wiring is required.
package all

import (
	"fmt"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/providers/buildtools"
	"github.com/jeanhua/lambda/internal/providers/cpp"
	"github.com/jeanhua/lambda/internal/providers/dotnet"
	"github.com/jeanhua/lambda/internal/providers/flutter"
	"github.com/jeanhua/lambda/internal/providers/gittools"
	"github.com/jeanhua/lambda/internal/providers/golang"
	"github.com/jeanhua/lambda/internal/providers/java"
	"github.com/jeanhua/lambda/internal/providers/node"
	"github.com/jeanhua/lambda/internal/providers/python"
	"github.com/jeanhua/lambda/internal/providers/rust"
	"github.com/jeanhua/lambda/internal/providers/uv"
)

// Providers returns a fresh instance of every built-in provider.
func Providers() []core.Provider {
	return []core.Provider{
		golang.New(),
		rust.New(),
		node.New(),
		java.New(),
		python.New(),
		uv.New(),
		flutter.New(),
		dotnet.New(),
		cpp.New(),
		buildtools.NewMaven(),
		buildtools.NewGradle(),
		buildtools.NewCMake(),
		buildtools.NewVcpkg(),
		gittools.NewGit(),
		gittools.NewGitHubCLI(),
		gittools.NewGitLFS(),
	}
}

// Register adds every built-in provider to reg.
func Register(reg *core.Registry) error {
	if reg == nil {
		return fmt.Errorf("无法注册工具链提供者：注册表为空")
	}
	for _, p := range Providers() {
		if err := reg.Register(p); err != nil {
			return err
		}
	}
	return nil
}
