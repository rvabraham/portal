// Package brand holds every branded and parity-preserved name in one place.
//
// The product is Portal. Binary names, directories, sockets, and the app
// identity are Portal's own. Wire protocol identifiers, env var names read
// by programs inside terminals, the Lua global, and terminal identity
// strings keep their Rex values for strict behavioral parity: programs that
// detect TERM_PROGRAM or REX_* must see a Rex-compatible terminal.
package brand

import "runtime"

// Binary names and install paths.
const (
	Binary        = "portal"      // main binary (server + CLI)
	OpenBinary    = "portal-open" // URL/file opener argv0 mode
	AppName       = "Portal"
	BundleID      = "dev.portal.app"
	URLScheme     = "portal"
	ConfigDirName = "portal" // ~/.config/portal
	StateDirName  = "portal" // ~/.local/state/portal
	RuntimeDirName = "portal" // $XDG_RUNTIME_DIR/portal
	TerminfoName  = "xterm-portal"
)

// PortalVersion is Portal's own version, reported by server.version and
// `portal version` as the implementation version.
const PortalVersion = "0.1.0-preview.1"

// Commit and BuiltAt are injected at build time with -ldflags; empty in
// development builds.
var (
	Commit   = ""
	BuiltAt  = ""
	IsDirty  = ""
	Platform = runtime.GOOS + "_" + runtime.GOARCH
)

// Parity profile: values cloned from the Rex parity target
// (rex 1.1.0-preview.4, API revision 69). These are behavior strings that
// programs and third-party Rex clients detect; they are not user-visible
// brand surfaces and MUST keep Rex's exact values.
const (
	// RexVersion is the version of the Rex parity target.
	RexVersion = "1.1.0-preview.4"

	// TermProgram is the TERM_PROGRAM value set in every terminal.
	TermProgram = "rex"
	// TermProgramVersion is the TERM_PROGRAM_VERSION value; it tracks the
	// parity target, not Portal's own version.
	TermProgramVersion = RexVersion
	// XTVersion is the DCS >| reply to XTVERSION queries.
	XTVersion = "rex " + RexVersion

	// APIRevision is the newest API revision the server speaks.
	APIRevision = 69
	// APIMinRevision is the oldest.
	APIMinRevision = 0

	// SubprotocolControl is the control channel WS subprotocol.
	SubprotocolControl = "rex.control.v1"
	// SubprotocolTerminal is the terminal data stream subprotocol.
	SubprotocolTerminal = "rex.data.terminal.v1"
	// SubprotocolBytes is the bytes stream subprotocol (uploads/tunnels).
	SubprotocolBytes = "rex.data.bytes.v1"
	// Canonical audio subprotocols (verified against Rex oracle).
	SubprotocolAudioMicPCM16k           = "rex.data.audio.microphone.pcm16k.v1"
	SubprotocolAudioSpeakerPCM24k       = "rex.data.audio.speaker.pcm24k.v1"
	SubprotocolAudioSpeakerPCM48kStereo = "rex.data.audio.speaker.pcm48k.stereo.v1"
	// Short aliases retained for M4 CLI/test compatibility.
	SubprotocolAudioPCM16k       = "rex.data.audio.pcm16k"
	SubprotocolAudioPCM24k       = "rex.data.audio.pcm24k"
	SubprotocolAudioPCM48kStereo = "rex.data.audio.pcm48k.stereo"
	// SubprotocolTailnetTCP is the tailnet TCP helper dial/listen subprotocol.
	SubprotocolTailnetTCP = "rex.tailnet.tcp.v1"

	// Helper binary names (pure Go, CGO_ENABLED=0).
	HelperTailscale = "portal-net-tailscale"
	HelperPair      = "portal-net-pair"

	// CreatorTerminal is the terminal block creator name.
	CreatorTerminal = "com.superlogical.terminal"
	// FlavorTerminalShell is the terminal shell flavor.
	FlavorTerminalShell = "com.superlogical.terminal.shell"

	CreatorFS         = "com.superlogical.fs"
	FlavorFS          = "com.superlogical.fs.fs"
	FlavorFSBrowser   = "com.superlogical.fs.browser"
	CreatorOnboarding = "com.superlogical.onboarding"
	FlavorOnboarding  = "com.superlogical.onboarding.onboarding"
	CreatorTunnel     = "com.superlogical.tunnel"
	FlavorTunnelDial  = "com.superlogical.tunnel.dial"
	FlavorTunnelListen = "com.superlogical.tunnel.listen"
	CreatorAudio      = "com.superlogical.audio"
	FlavorAudioMic    = "com.superlogical.audio.microphone"
	FlavorAudioSpkr   = "com.superlogical.audio.speaker"
	CreatorViewer     = "com.superlogical.viewer"
	FlavorViewerFile  = "com.superlogical.viewer.file"

	// LuaGlobal is the global table name the Lua engine exposes.
	LuaGlobal = "rex"

	// SnapshotMagic is the GHOSTSNP snapshot stream magic.
	SnapshotMagic = "GHOSTSNP"
	// APCFrame is the rex1 in-band control frame prefix.
	APCFrame = "rex1"
)

// Env var names, kept identical to Rex so programs inside terminals and
// scripts that read them keep working (values are Portal's where branded).
const (
	EnvMain        = "REX"             // value: absolute path to the portal binary
	EnvBlock       = "REX_BLOCK"       // value: block:<uuid>
	EnvServer      = "REX_SERVER"      // value: server endpoint (only when a portal command started the server)
	EnvBinDir      = "REX_BIN_DIR"     // value: dir of the portal binary
	EnvClient      = "REX_CLIENT"      // client id, set by script contexts
	EnvTerm        = "REX_TERM"        // overrides TERM
	EnvAutostart   = "REX_AUTOSTART"   // "0" disables autostart
	EnvRuntimeDir  = "REX_RUNTIME_DIR" // overrides the runtime dir
	EnvSession     = "REX_SESSION"     // read as a CLI fallback; not set in terminals
	EnvOSC7577Token = "OSC7577_TOKEN"  // per-PTY random token
)
