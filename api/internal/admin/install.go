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
	Version, Minimum, Digest, Base, Installer, Command string
	Assets                                             []string
}

var githubRelease = regexp.MustCompile(`^https://github\.com/[a-zA-Z0-9-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/releases/download/`)

// Use the verified release's repository even if the poller configuration changes.
func (c *Console) stableInstall(ctx context.Context) (installView, error) {
	var v installView
	var manifest []byte
	var tag, asset string
	err := c.fleet.DB.QueryRowContext(ctx, `SELECT version,tag,min_secure_version,manifest,url FROM booth_releases
 JOIN booth_release_channels USING(version) WHERE channel='stable'`).Scan(&v.Version, &tag, &v.Minimum, &manifest, &asset)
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
	v.Assets = []string{v.Installer, zip, stem + ".manifest.json", stem + ".manifest.sig"}
	return v, nil
}

func (c *Console) installAsset(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	v, err := c.stableInstall(r.Context())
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
	v, err := c.stableInstall(ctx)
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
			p.Install.Command = fmt.Sprintf(`& {
  $ErrorActionPreference = 'Stop'
  $dir = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid().ToString()))
  $zip = Join-Path $dir.FullName '%s'
  Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile $zip
  Expand-Archive -LiteralPath $zip -DestinationPath $dir.FullName
  & (Join-Path $dir.FullName 'install-booth.ps1') -EnrollCode '%s' -TimeZone 'SE Asia Standard Time'
}`, v.Installer, v.Base+v.Installer, p.Fleet.Code)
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
