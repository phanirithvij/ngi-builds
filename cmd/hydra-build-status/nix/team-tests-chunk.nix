{
  source,
  team,
  systemsJson,
  showBroken ? false,
  keysJson ? "[]",
  skipTestsJson ? "[]",
}:
let
  systems = builtins.fromJSON systemsJson;
  keys = builtins.fromJSON keysJson;
  skipTestNames = builtins.fromJSON skipTestsJson;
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
    safeHasAttr
    teamMembers
    ;

  isTeamOrMember =
    val:
    if isTeam val then
      true
    else
      let
        mRes = builtins.tryEval (val.meta.maintainers or [ ]);
        mList =
          if mRes.success then
            (if builtins.isList mRes.value then mRes.value else [ mRes.value ])
          else
            [ ];
      in
      teamMembers != [ ] && builtins.all (m: builtins.elem m mList) teamMembers;

  skipTestAttrs = {
    allDrivers = true;
    override = true;
    overrideDerivation = true;
    recurseForDerivations = true;
    passthru = true;
    nodes = true;
    config = true;
    options = true;
  };

  collectTestsFromKeys =
    prefix: set: attrList:
    lib.concatMap (
      name:
      let
        fullName = if prefix != "" then "${prefix}.${name}" else name;
      in
      if skipTestAttrs ? ${name} || builtins.elem fullName skipTestNames then
        [ ]
      else
        builtins.addErrorContext "while scanning nixosTests attr '${fullName}'" (
          let
            res = builtins.tryEval set.${name};
            val = if res.success then res.value else null;
          in
          if val == null then
            [ ]
          else if isDeriv val then
            if isTeamOrMember val then [ fullName ] else [ ]
          else if
            (builtins.tryEval (lib.isAttrs val && !(safeHasAttr "override" val) && !(safeHasAttr "_type" val)))
            .value or false
          then
            collectTestsFromKeys fullName val (lib.attrNames val)
          else
            [ ]
        )
    ) attrList;

  evalSystem =
    sys:
    let
      pkgs = if sys == builtins.head systems then basePkgs else mkPkgs sys;
      permPkgs = mkPermPkgs sys;
    in
    if pkgs.stdenv.hostPlatform.isLinux && (pkgs ? nixosTests) then
      let
        testNames = collectTestsFromKeys "" pkgs.nixosTests keys;
      in
      lib.concatMap (
        name: evalOne pkgs permPkgs pkgs.nixosTests permPkgs.nixosTests true ("nixosTests." + name) name
      ) testNames
    else
      [ ];
in
{
  tests = lib.concatMap evalSystem systems;
}
