{
  source,
  system,
}:
let
  common = import ./common.nix {
    inherit source;
    systems = [ system ];
  };
  pkgs = common.basePkgs;
  skipTop = {
    allDrivers = true;
    override = true;
    overrideDerivation = true;
    recurseForDerivations = true;
    passthru = true;
    nixpkgs = true;
  };
in
{
  keys =
    if (pkgs ? nixosTests) then
      builtins.filter (n: !(skipTop ? ${n})) (builtins.attrNames pkgs.nixosTests)
    else
      [ ];
}
