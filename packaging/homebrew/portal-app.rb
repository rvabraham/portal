cask "portal-app" do
  version "0.1.0-preview.1"
  sha256 "REPLACE_WITH_DMG_SHA256"

  url "https://github.com/rvabraham/portal/releases/download/v#{version}/Portal-#{version}-arm64.dmg"
  name "Portal"
  desc "Native macOS window server client for terminals"
  homepage "https://github.com/rvabraham/portal"

  depends_on macos: ">= :sequoia"
  depends_on arch: :arm64

  app "Portal.app"
  binary "#{appdir}/Portal.app/Contents/Helpers/Versions/Current/PortalServer.app/Contents/MacOS/portal"

  postflight do
    system_command "/usr/bin/xattr", args: ["-cr", "#{appdir}/Portal.app"], must_succeed: false
  end

  caveats <<~EOS
    Portal.app is ad-hoc signed and requires no Apple Developer ID.
    If macOS quarantines a manually downloaded DMG copy, run:
      xattr -cr /Applications/Portal.app
  EOS

  zap trash: [
    "~/Library/Application Support/dev.portal.app",
    "~/Library/Application Support/portal",
    "~/Library/Preferences/dev.portal.app.plist",
    "~/.config/portal",
    "~/.local/state/portal",
  ]
end
