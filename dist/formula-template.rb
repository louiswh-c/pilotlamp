# Homebrew formula template for pilotlamp (or a deployment fork of it).
# For the public upstream: fill in the tag and the tarball sha256 —
#   curl -L https://github.com/louiswh-c/pilotlamp/archive/refs/tags/v0.3.1.tar.gz | shasum -a 256
# For a private fork, see FORKING.md for the git-based url form.
class Pilotlamp < Formula
  desc "Tiny macOS control panel for local dev: one binary runs Vite + Caddy"
  homepage "https://github.com/louiswh-c/pilotlamp"
  url "https://github.com/louiswh-c/pilotlamp/archive/refs/tags/v0.3.1.tar.gz"
  sha256 "REPLACE_WITH_TARBALL_SHA256"
  license "MIT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(ldflags: "-s -w")
  end

  test do
    assert_match "pilotlamp #{version}", shell_output("#{bin}/pilotlamp -version")
  end
end
