{
  description = "Chapter City — self-hosted manga/manhwa/manhua automation and library manager";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = {
    self,
    nixpkgs,
    flake-utils,
  }:
    flake-utils.lib.eachDefaultSystem (
      system: let
        pkgs = import nixpkgs {
          inherit system;
        };
      in {
        devShells.default = pkgs.mkShell {
          packages = with pkgs; [
            go_1_26
            gopls
            delve
            templ
            tailwindcss_4
            golangci-lint
            govulncheck
            air
            atlas
            sqlite
            gnumake
          ];

          shellHook = ''
            echo "Chapter City dev shell ready ($(go version | awk '{print $3}'), templ $(templ version), tailwindcss $(tailwindcss --help | awk 'NR==1 {print $NF}'))"
          '';
        };
      }
    );
}
