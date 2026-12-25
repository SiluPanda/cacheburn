class Cacheburn < Formula
  desc "See why your Claude Code and Codex prompt cache keeps busting, in dollars"
  homepage "https://github.com/SiluPanda/cacheburn"
  license "MIT"
  head "https://github.com/SiluPanda/cacheburn.git", branch: "main"

  # On v0.1.0 GitHub Release publish, replace head-only build with prebuilt
  # release tarball URLs and SHA-256 checksums from dist/checksums.txt.
  depends_on "go" => :build

  def install
    ldflags = "-s -w -X main.Version=v0.1.0"
    system "go", "build", *std_go_args(ldflags: ldflags), "./cmd/cacheburn"
  end

  test do
    assert_match "cacheburn", shell_output("#{bin}/cacheburn version")
    assert_match "PREFIX_BUSTED", shell_output("#{bin}/cacheburn demo --format json")
  end
end
