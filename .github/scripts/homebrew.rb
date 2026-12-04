require "digest"
require "fileutils"

version, dist, output = ARGV
unless version && version.match?(/\A\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?\z/) && dist && output
  abort "Usage: ruby homebrew.rb VERSION DIST OUTPUT"
end

checksums = %w[arm64 amd64].to_h do |arch|
  archive = File.join(dist, "venik_#{version}_darwin_#{arch}.tar.gz")
  [arch, Digest::SHA256.file(archive).hexdigest]
end

formula = <<~RUBY
  class Venik < Formula
    desc "Disk usage analyzer for macOS with snapshots and cleanup suggestions"
    homepage "https://github.com/idsulik/venik"
    version "#{version}"

    depends_on :macos

    on_arm do
      url "https://github.com/idsulik/venik/releases/download/v#{version}/venik_#{version}_darwin_arm64.tar.gz"
      sha256 "#{checksums.fetch("arm64")}"
    end

    on_intel do
      url "https://github.com/idsulik/venik/releases/download/v#{version}/venik_#{version}_darwin_amd64.tar.gz"
      sha256 "#{checksums.fetch("amd64")}"
    end

    def install
      bin.install "venik"
      pkgshare.install "skills"
    end

    def caveats
      <<~EOS
        Grant Full Disk Access to the installed venik binary for complete background scans.
        Claude Code skill: ln -s \#{opt_pkgshare}/skills/venik ~/.claude/skills/venik
      EOS
    end

    test do
      assert_match version.to_s, shell_output("\#{bin}/venik --version")
      report = JSON.parse(shell_output("\#{bin}/venik scan \#{testpath} --json --no-compare"))
      assert_equal 1, report.fetch("schema_version")
    end
  end
RUBY

FileUtils.mkdir_p(File.dirname(output))
File.write(output, formula)
