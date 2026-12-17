{
  source,
  team,
  systemsJson,
  showBroken ? false,
}:
let
  systems = builtins.fromJSON systemsJson;
  common = import ./common.nix {
    inherit
      source
      systems
      team
      showBroken
      ;
  };
  inherit (common)
    basePkgs
    evalOne
    isDeriv
    isTeam
    lib
    mkPermPkgs
    mkPkgs
    ;

  isPkgSet =
    pkg: (builtins.tryEval (lib.isAttrs pkg && (pkg.recurseForDerivations or false))).value or false;

  collectNames =
    prefix: set:
    lib.concatMap (
      name:
      let
        res = builtins.tryEval set.${name};
        pkg = if res.success then res.value else null;
        fullName = if prefix != null then "${prefix}.${name}" else name;
      in
      if pkg == null then
        [ ]
      else if isDeriv pkg then
        if isTeam pkg then [ fullName ] else [ ]
      else if isPkgSet pkg then
        collectNames fullName pkg
      else
        [ ]
    ) (lib.attrNames set);

  attrNames = collectNames null basePkgs;

  evalSystem =
    sys:
    let
      pkgs = if sys == builtins.head systems then basePkgs else mkPkgs sys;
      permPkgs = mkPermPkgs sys;
    in
    lib.concatMap (name: evalOne pkgs permPkgs pkgs permPkgs false name name) attrNames;
in
{
  packages = lib.concatMap evalSystem systems;
}
