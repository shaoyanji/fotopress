{
  description = "fotopress: photobooks and calendars with print-API ordering";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = "0.4.0";
      # Replace with the real hash after the first build (nix prints it).
      vendorHash = nixpkgs.lib.fakeHash;
    in {
      packages = forAll (pkgs: rec {
        # Headless CLI: pure Go, no graphics libraries.
        fotopress = pkgs.buildGoModule {
          pname = "fotopress";
          inherit version vendorHash;
          src = ./.;
          subPackages = [ "cmd/fotopress" ];
          env.CGO_ENABLED = "0";
          ldflags = [ "-s" "-w" "-X github.com/shaoyanji/fotopress/internal/cli.Version=${version}" ];
        };

        # Native editor window (Gio, build tag "gui").
        fotopress-gui = pkgs.buildGoModule {
          pname = "fotopress-gui";
          inherit version vendorHash;
          src = ./.;
          subPackages = [ "cmd/fotopress-gui" ];
          tags = [ "gui" ];
          ldflags = [ "-s" "-w" ];
          nativeBuildInputs = [ pkgs.pkg-config pkgs.makeWrapper ];
          buildInputs = with pkgs; [
            wayland libxkbcommon vulkan-headers vulkan-loader libGL libffi
            xorg.libX11 xorg.libxcb xorg.libXcursor xorg.libXfixes
          ];
          # Gio loads these at run time.
          postFixup = ''
            wrapProgram $out/bin/fotopress-gui \
              --prefix LD_LIBRARY_PATH : ${pkgs.lib.makeLibraryPath (with pkgs; [
                wayland libxkbcommon vulkan-loader libGL libffi xorg.libX11 xorg.libxcb xorg.libXcursor xorg.libXfixes
              ])}
          '';
        };

        default = fotopress;
      });

      devShells = forAll (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go gopls gotools pkg-config
            wayland wayland-protocols libxkbcommon
            vulkan-headers vulkan-loader libGL libffi
            xorg.libX11 xorg.libxcb xorg.libXcursor xorg.libXfixes
          ];
          shellHook = ''
            export LD_LIBRARY_PATH=${pkgs.lib.makeLibraryPath (with pkgs; [ wayland libxkbcommon vulkan-loader libGL libffi xorg.libX11 xorg.libxcb xorg.libXcursor xorg.libXfixes ])}:$LD_LIBRARY_PATH
            echo "headless:  CGO_ENABLED=0 go test ./..."
            echo "gui:       go run -tags gui ./cmd/fotopress-gui"
          '';
        };
      });
    };
}
