package cpp

import (
	"context"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// ListVersions implements core.VersionLister.
//
// The returned values are component choices, not upstream compiler versions:
// C / C++ toolchains are system packages in practice, so Lambda exposes a
// small set of curated component bundles installed via OS package managers
// (winget, Homebrew, apt, dnf, pacman) or documented manual commands.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []domain.VersionOption{
		{Version: choiceRecommended, Label: "推荐", Latest: true},
		{Version: choiceMSVC, Label: "MSVC 生成工具（Visual Studio Build Tools）"},
		{Version: choiceLLVM, Label: "LLVM / Clang"},
		{Version: choiceCMake, Label: "CMake"},
		{Version: choiceNinja, Label: "Ninja"},
		{Version: choiceGCC, Label: "GCC（MSYS2 MinGW-w64）"},
	}, nil
}
