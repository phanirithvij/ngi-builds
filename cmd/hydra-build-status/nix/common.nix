{
  source,
  systems,
  team ? null,
  showBroken ? false,
}:
let
  isTarball =
    builtins.substring 0 7 source == "http://" || builtins.substring 0 8 source == "https://";
  nixpkgsSrc = if isTarball then fetchTarball source else (/. + source);

  mkPkgs =
    system:
    import nixpkgsSrc {
      inherit system;
      config = {
        allowBroken = true;
        allowUnfree = false;
        allowAliases = false;
      };
    };

  mkPermPkgs =
    system:
    import nixpkgsSrc {
      inherit system;
      config = {
        allowBroken = true;
        allowUnfree = true;
        allowUnsupportedSystem = true;
        allowInsecurePredicate = _: true;
        allowAliases = false;
      };
    };

  basePkgs = mkPkgs (builtins.head systems);
  inherit (basePkgs) lib;

  myTeam =
    if team == null || !builtins.hasAttr team lib.teams then
      throw "Team '${toString team}' not found in lib.teams"
    else
      lib.teams.${team};

  teamMembers = myTeam.members or [ ];

  isTeam =
    pkg:
    let
      res = builtins.tryEval (
        if builtins.hasAttr "teams" (pkg.meta or { }) then
          if builtins.isList pkg.meta.teams then
            builtins.elem myTeam pkg.meta.teams
          else
            myTeam == pkg.meta.teams
        else
          false
      );
    in
    res.success && res.value;

  isDeriv = pkg: (builtins.tryEval (lib.isDerivation pkg)).value or false;
  safeHasAttr = a: set: (builtins.tryEval (builtins.hasAttr a set)).value or false;

  evalOne =
    pkgs: permPkgs: root: permRoot: isTest: displayName: name:
    let
      parts = lib.splitString "." name;
      res = builtins.tryEval (lib.attrByPath parts null root);
      drv = if res.success then res.value else null;
      avail =
        drv != null
        && ((builtins.tryEval (lib.meta.availableOn pkgs.stdenv.hostPlatform drv)).value or false);
      broken = if avail then ((builtins.tryEval (drv.meta.broken or false)).value or false) else true;
      unfree =
        if avail && !broken then ((builtins.tryEval (drv.meta.unfree or false)).value or false) else false;
      brokenOk = showBroken || !broken;
      canEval = avail && brokenOk && !unfree;
      out = if canEval then builtins.tryEval drv.outPath else { success = false; };
      permOut =
        if canEval && !out.success then
          let
            permRes = builtins.tryEval (lib.attrByPath parts null permRoot);
          in
          if permRes.success && permRes.value != null then
            builtins.tryEval permRes.value.outPath
          else
            { success = false; }
        else
          { success = true; };
    in
    if out.success then
      [
        {
          name = displayName;
          path = builtins.unsafeDiscardStringContext out.value;
          system = pkgs.stdenv.hostPlatform.system;
          inherit isTest;
        }
      ]
    else if canEval && !permOut.success then
      [
        {
          name = displayName;
          path = "";
          system = pkgs.stdenv.hostPlatform.system;
          evalFailed = true;
          inherit isTest;
        }
      ]
    else
      [ ];
in
{
  inherit
    basePkgs
    evalOne
    isDeriv
    isTeam
    lib
    mkPermPkgs
    mkPkgs
    safeHasAttr
    teamMembers
    ;
}
