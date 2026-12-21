{
  description = "Portal: open window server for terminals (rex 1.1.0-preview.1 parity)";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = nixpkgs.lib.genAttrs supportedSystems;
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.stdenv.mkDerivation {
            pname = "portal";
            version = "0.1.0-preview.1";
            src = self;

            nativeBuildInputs = [
              pkgs.go
              pkgs.pkg-config
              pkgs.zig
              pkgs.curl
              pkgs.xz
            ];

            # Building libghostty-vt requires vendored sources staged by bootstrap-*.sh
            # or a prebuilt libghostty-vt derivation passed via PORTAL_LIBGHOSTTY_PC.
            buildPhase = ''
              runHook preBuild
              export HOME="$TMPDIR"
              export GOCACHE="$TMPDIR/go-cache"
              export GOPATH="$TMPDIR/gopath"
              if [ -n "''${PORTAL_LIBGHOSTTY_PC:-}" ]; then
                export PKG_CONFIG_PATH="$PORTAL_LIBGHOSTTY_PC''${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
              fi
              CGO_ENABLED=1 go build -o portal ./cmd/portal
              CGO_ENABLED=1 go build -o portaldev ./cmd/portaldev
              CGO_ENABLED=0 go build -o portal-net-tailscale ./cmd/portal-net-tailscale
              CGO_ENABLED=0 go build -o portal-net-pair ./cmd/portal-net-pair
              runHook postBuild
            '';

            installPhase = ''
              runHook preInstall
              mkdir -p "$out/bin"
              install -m 0755 portal portaldev portal-net-tailscale portal-net-pair "$out/bin/"
              ln -s portal "$out/bin/portal-open"
              runHook postInstall
            '';

            meta = with nixpkgs.lib; {
              description = "Open window server for terminals";
              homepage = "https://github.com/rvabraham/portal";
              license = licenses.mit;
              platforms = supportedSystems;
              mainProgram = "portal";
            };
          };
          portal = self.packages.${system}.default;
        });

      devShells = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = [
              pkgs.go
              pkgs.pkg-config
              pkgs.zig
              pkgs.jq
              pkgs.curl
            ];
          };
        });

      nixosModules = rec {
        portal = { config, lib, pkgs, ... }:
          let
            cfg = config.services.portal;
          in
          {
            options.services.portal = {
              enable = lib.mkEnableOption "Portal shared terminal window server";
              package = lib.mkOption {
                type = lib.types.package;
                default = self.packages.${pkgs.system}.portal;
                description = "Portal package to run.";
              };
              socketPath = lib.mkOption {
                type = lib.types.str;
                default = "/run/portal/server.sock";
                description = "Unix domain socket path for the shared Portal server.";
              };
              group = lib.mkOption {
                type = lib.types.str;
                default = "portal";
                description = "Unix group allowed to connect to the shared socket.";
              };
            };

            config = lib.mkIf cfg.enable {
              users.groups.${cfg.group} = { };
              users.users.portal = {
                isSystemUser = true;
                group = cfg.group;
                home = "/var/lib/portal";
                createHome = true;
              };
              systemd.services.portal = {
                description = "Portal Terminal Window Server";
                after = [ "network.target" ];
                wantedBy = [ "multi-user.target" ];
                serviceConfig = {
                  User = "portal";
                  Group = cfg.group;
                  RuntimeDirectory = "portal";
                  RuntimeDirectoryMode = "0770";
                  StateDirectory = "portal";
                  ExecStart = "${cfg.package}/bin/portal server run --socket ${cfg.socketPath}";
                  Restart = "on-failure";
                  RestartSec = "2s";
                  NoNewPrivileges = true;
                  ProtectSystem = "strict";
                  PrivateTmp = true;
                };
              };
            };
          };
        default = portal;
      };
    };
}
