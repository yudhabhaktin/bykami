package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"

	"github.com/bhaktiyudha/bykami/api/internal/releases"
)

type installView struct {
	Version, Minimum, Digest, Base, Installer, Setup, Command, Channel string
	Assets                                                             []string
}

var githubRelease = regexp.MustCompile(`^https://github\.com/[a-zA-Z0-9-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/releases/download/`)

// Use the verified release's repository even if the poller configuration changes.
// Stable is preferred; while none is assigned the pilot release is offered so
// the first booth can still be installed from this console instead of by hand.
func (c *Console) installRelease(ctx context.Context) (installView, error) {
	var v installView
	var manifest []byte
	var tag, asset string
	err := c.fleet.DB.QueryRowContext(ctx, `SELECT r.version,r.tag,r.min_secure_version,r.manifest,r.url,c.channel
 FROM booth_releases r JOIN booth_release_channels c USING(version)
 WHERE c.channel IN ('stable','pilot')
 ORDER BY CASE c.channel WHEN 'stable' THEN 0 ELSE 1 END, c.assigned_at DESC LIMIT 1`).Scan(&v.Version, &tag, &v.Minimum, &manifest, &asset, &v.Channel)
	if errors.Is(err, sql.ErrNoRows) {
		return installView{}, nil
	}
	if err != nil {
		return v, err
	}
	var m struct{ Files []struct{ SHA256 string } }
	if json.Unmarshal(manifest, &m) == nil && len(m.Files) == 1 {
		v.Digest = m.Files[0].SHA256
	}
	stem := "bykami-booth-" + v.Version
	zip := stem + "-win-x64.zip"
	base := githubRelease.FindString(asset) + tag + "/"
	if !releases.Version(v.Version) || tag != "booth-v"+v.Version || !githubRelease.MatchString(asset) || asset != base+zip {
		return v, nil
	}
	v.Base = base
	v.Installer = stem + "-installer.zip"
	v.Setup = stem + "-setup.exe"
	v.Assets = []string{v.Installer, zip, stem + ".manifest.json", stem + ".manifest.sig", v.Setup}
	return v, nil
}

// installCommand builds the PowerShell block shown after issuing an enrollment
// code. A stable install uses the public stable offer. A pilot release has no
// public per-version endpoint, so its command downloads the installer plus the
// three release assets into one folder and installs them pinned with
// -ReleaseDir and -Version (the installer's documented pilot path).
func installCommand(v installView, code string) string {
	if v.Channel == "pilot" {
		stem := "bykami-booth-" + v.Version
		return fmt.Sprintf(`& {
  $ErrorActionPreference = 'Stop'
  $dir = (New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('bykami-pilot-' + [guid]::NewGuid().ToString()))).FullName
  $zip = Join-Path $dir '%s'
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile $zip
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile (Join-Path $dir '%s')
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile (Join-Path $dir '%s')
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile (Join-Path $dir '%s')
  $unpack = Join-Path $dir 'installer'
  Expand-Archive -LiteralPath $zip -DestinationPath $unpack
  & (Join-Path $unpack 'install-booth.ps1') -ReleaseDir $dir -Version '%s' -EnrollCode '%s' -TimeZone 'SE Asia Standard Time'
}`, v.Installer, v.Base+v.Installer,
			v.Base+stem+"-win-x64.zip", stem+"-win-x64.zip",
			v.Base+stem+".manifest.json", stem+".manifest.json",
			v.Base+stem+".manifest.sig", stem+".manifest.sig",
			v.Version, code)
	}
	return fmt.Sprintf(`& {
  $ErrorActionPreference = 'Stop'
  $dir = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid().ToString()))
  $zip = Join-Path $dir.FullName '%s'
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile $zip
  Expand-Archive -LiteralPath $zip -DestinationPath $dir.FullName
  & (Join-Path $dir.FullName 'install-booth.ps1') -EnrollCode '%s' -TimeZone 'SE Asia Standard Time'
}`, v.Installer, v.Base+v.Installer, code)
}

func (c *Console) installAsset(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	v, err := c.installRelease(r.Context())
	if err != nil {
		c.fleetError(w, err)
		return
	}
	name := r.PathValue("name")
	if !slices.Contains(v.Assets, name) {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, v.Base+name, http.StatusFound)
}

func (c *Console) installPage(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	_, manager, _, _, _ := c.operator(r)
	v, err := c.installRelease(ctx)
	if err != nil {
		c.fleetError(w, err)
		return
	}
	p := page{Operator: op, Title: "Instalasi booth", Nav: "install", CSRF: csrfToken(r), CanManage: manager, Install: v}
	if r.Method == http.MethodPost {
		if v.Base == "" {
			http.NotFound(w, r)
			return
		}
		p.Fleet.ScopeID = r.PostFormValue("scope_id")
		p.Fleet.Code, err = c.fleet.Code(ctx, p.Fleet.ScopeID, op)
		if err == nil {
			p.Install.Command = installCommand(v, p.Fleet.Code)
		}
	} else if manager && v.Base != "" {
		p.Fleet.Booths, err = fleetRows(ctx, c.fleet.DB, "SELECT id,name FROM booths WHERE revoked_at IS NULL ORDER BY name")
	}
	if err != nil {
		c.fleetError(w, err)
		return
	}
	c.render(w, r, 200, "install.html", p)
}
