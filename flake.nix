{
  description = "ingestr data ingestion CLI";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/a349d4b3ce421fa2a68b233bf13609665ebf0884";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
    in {
      packages = nixpkgs.lib.genAttrs systems (system:
        let pkgs = nixpkgs.legacyPackages.${system};
        in {
          default = pkgs.buildGo126Module {
            pname = "ingestr";
            version = "dev";
            src = self;
            vendorHash = "sha256-1cTnGsBCkengUAittDYcH7DLTyvM8tNsfaq37b/K6xQ=";
            # go mod vendor omits nested C and C++ headers used by the ADBC driver manager.
            modPostBuild = ''
              adbc=github.com/apache/arrow-adbc/go/adbc
              cp -r "$GOPATH/pkg/mod/$adbc"@*/drivermgr/{arrow-adbc,vendored} "vendor/$adbc/drivermgr/"
            '';
            subPackages = [ "." ];
            preBuild = ''
              if test -f vendor/modules.txt; then
                go run ./cmd/genregistry
              fi
            '';
            ldflags = [ "-s" "-w" "-X github.com/bruin-data/ingestr/cmd.Version=${self.shortRev or "dev"}" ];
            postInstall = ''
              install -Dm644 -t "$out/share/doc/ingestr" LICENSE THIRD_PARTY_LICENSES.txt
            '';
            meta.mainProgram = "ingestr";
          };
        });
    };
}
