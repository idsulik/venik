class Venik < Formula
  desc "Disk usage analyzer for macOS with snapshots and cleanup suggestions"
  homepage "https://github.com/idsulik/venik"
  version "0.1.0"

  depends_on :macos

  on_arm do
    url "https://github.com/idsulik/venik/releases/download/v0.1.0/venik_0.1.0_darwin_arm64.tar.gz"
    sha256 "bbfc3127a79a8df0604d1873d266df43e6520529d99d81e795b00a2993dd3515"
  end

  on_intel do
    url "https://github.com/idsulik/venik/releases/download/v0.1.0/venik_0.1.0_darwin_amd64.tar.gz"
    sha256 "fb75645da30b719d0696ac918547b65cb2bf5bfb1b08aa549ac1ea958fb7b361"
  end

  def install
    bin.install "venik"
    pkgshare.install "skills"
  end

  def caveats
    <<~EOS
      Grant Full Disk Access to the installed venik binary for complete background scans.
      Claude Code skill: ln -s #{opt_pkgshare}/skills/venik ~/.claude/skills/venik
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/venik --version")
    report = JSON.parse(shell_output("#{bin}/venik scan #{testpath} --json --no-compare"))
    assert_equal 1, report.fetch("schema_version")
  end
end
