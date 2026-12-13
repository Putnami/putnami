package toolchain

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RuffVersion is the Ruff release the lint runs.
const RuffVersion = "0.17.6"

// RuffWheel is one published wheel of RuffVersion and the sha256 of its
// bytes, as PyPI lists it.
type RuffWheel struct {
	File   string
	SHA256 string
}

// RuffWheels are the wheels of RuffVersion the lint installs from: Linux
// x86_64 and aarch64 (manylinux and musllinux), macOS x86_64 and arm64, and
// Windows x86_64. uv installs only a wheel whose digest is listed here.
var RuffWheels = []RuffWheel{
	{"ruff-0.17.6-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", "aa3b08254a732acba246891089a152c47c5733dc36b8ecb76ce8602f8326e5e4"},
	{"ruff-0.17.6-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.whl", "435241c61af5909a022f76219d3d1bf24730dc1bf0acabb5ddf4b569ab3cbb30"},
	{"ruff-0.17.6-py3-none-musllinux_1_2_x86_64.whl", "3db61f5015600543a581b07fa7f6f64afa0eeedefe16034cadd88c4074087582"},
	{"ruff-0.17.6-py3-none-musllinux_1_2_aarch64.whl", "fb589e032806bb942e4fb526f30b80a1a64112147ed9f1d38cc3de2e255b6f45"},
	{"ruff-0.17.6-py3-none-macosx_10_12_x86_64.whl", "9d44ef2140402043fd6f689ef541858b80883a8b0a02e38539ef0614ebe57d0c"},
	{"ruff-0.17.6-py3-none-macosx_11_0_arm64.whl", "9fbddc08577592e283c265d865e0182de6e33db185494db7b06290d989d888e5"},
	{"ruff-0.17.6-py3-none-win_amd64.whl", "9cd2fd9923e9806b8b6b67a3469e2258e84bd4d21e45d5a1a690afdfb9c8e57d"},
}

// RuffRequirementsFile is the name of the requirements file the lint writes
// in its output directory.
const RuffRequirementsFile = "ruff-requirements.txt"

// RuffRequirements is the requirements file that pins RuffVersion with the
// digest of every wheel in RuffWheels.
func RuffRequirements() string {
	var b strings.Builder
	b.WriteString("ruff==" + RuffVersion)
	for _, wheel := range RuffWheels {
		b.WriteString(" \\\n    --hash=sha256:" + wheel.SHA256)
	}
	b.WriteString("\n")
	return b.String()
}

// WriteRuffRequirements writes RuffRequirements to RuffRequirementsFile in
// dir, creating dir, and returns the file's path. The file is replaced
// whole, so a concurrent reader sees either the old or the new content.
func WriteRuffRequirements(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create the Ruff requirements directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, RuffRequirementsFile+".*")
	if err != nil {
		return "", fmt.Errorf("write the Ruff requirements: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(RuffRequirements()); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write the Ruff requirements: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("write the Ruff requirements: %w", err)
	}
	path := filepath.Join(dir, RuffRequirementsFile)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("write the Ruff requirements: %w", err)
	}
	return path, nil
}

// RuffInstallDir is the directory under dir the pinned Ruff installs into.
func RuffInstallDir(dir string) string {
	return filepath.Join(dir, "ruff-"+RuffVersion)
}

// RuffInstallArgs builds the uv command that installs the Ruff of
// requirements into target, run by the uv program at uv. uv requires a
// listed sha256 for every distribution it installs, installs no dependency
// the file does not list, and never builds from a source distribution.
// Returns: [uv, "pip", "install", "--require-hashes", "--no-deps",
// "--only-binary", ":all:", "--target", target, "--requirements", requirements]
func RuffInstallArgs(uv, requirements, target string) []string {
	return []string{
		uv, "pip", "install", "--require-hashes", "--no-deps", "--only-binary", ":all:",
		"--target", target, "--requirements", requirements,
	}
}

// RuffProgram is the Ruff executable that RuffInstallArgs installs into
// target.
func RuffProgram(target string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(target, "Scripts", "ruff.exe")
	}
	return filepath.Join(target, "bin", "ruff")
}
