class Portal < Formula
  desc "Open window server for terminals, compatible with Rex"
  homepage "https://github.com/rvabraham/portal"
  license "MIT"
  version "0.1.0-preview.1"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/rvabraham/portal/releases/download/v#{version}/portal-darwin-arm64.tar.gz"
      sha256 "REPLACE_WITH_DARWIN_ARM64_SHA256"
    else
      url "https://github.com/rvabraham/portal/releases/download/v#{version}/portal-darwin-amd64.tar.gz"
      sha256 "REPLACE_WITH_DARWIN_AMD64_SHA256"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/rvabraham/portal/releases/download/v#{version}/portal-linux-arm64.tar.gz"
      sha256 "REPLACE_WITH_LINUX_ARM64_SHA256"
    else
      url "https://github.com/rvabraham/portal/releases/download/v#{version}/portal-linux-amd64.tar.gz"
      sha256 "REPLACE_WITH_LINUX_AMD64_SHA256"
    end
  end

  def install
    bin.install "portal"
    bin.install "portal-net-tailscale"
    bin.install "portal-net-pair"
    bin.install "portaldev" if File.exist?("portaldev")
    bin.install_symlink "portal" => "portal-open"
  end

  service do
    run [opt_bin/"portal", "server", "run"]
    keep_alive true
    log_path var/"log/portal.log"
    error_log_path var/"log/portal.err.log"
  end

  test do
    assert_match "portal", shell_output("#{bin}/portal version")
  end
end
