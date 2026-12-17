{
  description = "NGI Nixpkgs Hydra build status tracker and static dashboard";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];

      forEachSystem = nixpkgs.lib.genAttrs systems;
    in
    {
      packages = forEachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          hydra-build-status = pkgs.buildGoModule {
            pname = "hydra-build-status";
            version = "0.3.0";
            src = ./.;
            subPackages = [ "cmd/hydra-build-status" ];
            vendorHash = "sha256-BX4Y6g51jPE7IbePSnqGUqhDQyFvGYhahMn95qpSOiQ=";
            env.CGO_ENABLED = 0;

            meta = {
              description = "Report Hydra build status across NixOS/Nixpkgs channels and render a static dark build matrix";
              homepage = "https://github.com/phanirithvij/ngi-builds";
              license = pkgs.lib.licenses.unlicense;
              mainProgram = "hydra-build-status";
            };
          };

          default = self.packages.${system}.hydra-build-status;
        }
      );

      devShells = forEachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = [
              pkgs.go
            ];
          };
        }
      );
    };
}
