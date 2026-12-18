package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dbcanvas/internal/clustercadet"
)

// The add-on cache: what Cluster Cadet's add-ons download (binaries, container images, a
// vulnerability database, .deb files) is kept under <data>/assets/addons/<add-on>/<arch>/, so a
// second install, on this cluster or the next, needs no internet. The pack declares each
// download as an asset (clustercadet.AddonAsset); the install script uses the copy it finds
// under /root/.clustercadet/assets/<add-on>/ and downloads only what is missing.

// addonCacheDir is the cache's root; main sets it from the data folder. Empty turns the cache off.
var addonCacheDir string

// addonCacheMu serialises filling one cached file, so two clusters do not download it twice.
var addonCacheMu sync.Map // path -> *sync.Mutex

func addonCacheLock(p string) func() {
	m, _ := addonCacheMu.LoadOrStore(p, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ccNodeAssetDir is where an add-on's assets go on a node.
func ccNodeAssetDir(addon string) string { return "/root/.clustercadet/assets/" + addon }

// ccNodeArch is the cluster's architecture as Go names it (amd64, arm64).
func (a *App) ccNodeArch(ctx context.Context, cp clusterCadetNode) string {
	out, err := a.ccExec(ctx, cp, "uname -m", nil, 20*time.Second)
	if err != nil {
		return ""
	}
	switch strings.TrimSpace(out) {
	case "aarch64", "arm64":
		return "arm64"
	case "x86_64", "amd64":
		return "amd64"
	}
	return ""
}

// clusterCadetAddonAssets puts an add-on's cached assets on the cluster before its install,
// filling the cache from the internet first where it is empty. Best-effort throughout: what
// cannot be cached or copied is left to the install script, which downloads it as before.
func (a *App) clusterCadetAddonAssets(ctx context.Context, cp clusterCadetNode, nodes []clusterCadetNode, ad *clustercadet.AddonFile) {
	if addonCacheDir == "" || len(ad.Assets) == 0 {
		return
	}
	arch := a.ccNodeArch(ctx, cp)
	if arch == "" {
		return
	}
	dir := filepath.Join(addonCacheDir, ad.Name, arch)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	nodeDir := ccNodeAssetDir(ad.Name)
	for _, n := range nodes {
		a.ccExec(ctx, n, "mkdir -p "+shellQuote(nodeDir), nil, 20*time.Second)
	}
	for _, as := range ad.Assets {
		local := filepath.Join(dir, as.Name)
		switch {
		case as.URL != "" || len(as.URLs) > 0:
			u := as.URL
			if len(as.URLs) > 0 {
				u = as.URLs[arch]
			}
			if u == "" {
				continue
			}
			uname := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[arch]
			u = strings.NewReplacer("{{arch}}", arch, "{{uname}}", uname).Replace(u)
			if err := addonCacheFetch(ctx, local, u, as.SHA256[arch]); err != nil {
				log.Printf("add-on cache: %s/%s: %v", ad.Name, as.Name, err)
				continue
			}
			for _, n := range nodes {
				a.ccPutFile(ctx, n, local, nodeDir, as.Name)
			}
		case as.Image != "":
			if err := a.addonCacheImage(ctx, local, as.Image, arch); err != nil {
				log.Printf("add-on cache: %s/%s: %v", ad.Name, as.Name, err)
				continue
			}
			ref := as.Image
			for _, n := range nodes {
				if _, err := a.ccExec(ctx, n, "ctr -n k8s.io images ls -q | grep -qxF "+shellQuote(ref), nil, 30*time.Second); err == nil {
					continue // the node has it already
				}
				if a.ccPutFile(ctx, n, local, nodeDir, as.Name) {
					a.ccExec(ctx, n, "ctr -n k8s.io images import --all-platforms "+shellQuote(nodeDir+"/"+as.Name)+" >/dev/null 2>&1 || ctr -n k8s.io images import "+shellQuote(nodeDir+"/"+as.Name)+" >/dev/null; rm -f "+shellQuote(nodeDir+"/"+as.Name), nil, 5*time.Minute)
				}
			}
		case as.Harvest != "":
			// A copy from an earlier install goes back where the install leaves it.
			if fi, err := os.Stat(local); err == nil && fi.Size() > 0 {
				a.ccPutTar(ctx, cp, local, path.Dir(as.Harvest))
			}
		}
	}
}

// clusterCadetAddonHarvest keeps, after a successful install, what the install left at each
// harvest path, when the cache has no copy or one older than a week.
func (a *App) clusterCadetAddonHarvest(ctx context.Context, cp clusterCadetNode, ad *clustercadet.AddonFile) {
	if addonCacheDir == "" {
		return
	}
	var arch string
	for _, as := range ad.Assets {
		if as.Harvest == "" {
			continue
		}
		if arch == "" {
			if arch = a.ccNodeArch(ctx, cp); arch == "" {
				return
			}
		}
		local := filepath.Join(addonCacheDir, ad.Name, arch, as.Name)
		if fi, err := os.Stat(local); err == nil && fi.Size() > 0 && time.Since(fi.ModTime()) < 7*24*time.Hour {
			continue
		}
		unlock := addonCacheLock(local)
		err := a.addonCacheHarvest(ctx, cp, as.Harvest, local)
		unlock()
		if err != nil {
			log.Printf("add-on cache: keeping %s/%s: %v", ad.Name, as.Name, err)
		}
	}
}

func (a *App) addonCacheHarvest(ctx context.Context, cp clusterCadetNode, from, local string) error {
	if _, err := a.ccExec(ctx, cp, "test -e "+shellQuote(from), nil, 20*time.Second); err != nil {
		return fmt.Errorf("%s is not there after the install", from)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	rc, err := a.engCtx(cctx).GetArchiveStream(cctx, cp.id, from)
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeAtomic(local, rc, "")
}

// addonCacheFetch fills local from u once; a set sum must match.
func addonCacheFetch(ctx context.Context, local, u, sum string) error {
	unlock := addonCacheLock(local)
	defer unlock()
	if fi, err := os.Stat(local); err == nil && fi.Size() > 0 {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	return writeAtomic(local, resp.Body, sum)
}

// addonCacheImage fills local with a saved image once. The image is pulled for the cluster's
// architecture; Docker saves what it holds for the host's, so a cluster of another
// architecture than the host gets no cached image (its nodes pull it as before).
func (a *App) addonCacheImage(ctx context.Context, local, ref, arch string) error {
	unlock := addonCacheLock(local)
	defer unlock()
	if fi, err := os.Stat(local); err == nil && fi.Size() > 0 {
		return nil
	}
	if a.docker == nil {
		return fmt.Errorf("no Docker to pull with")
	}
	if h := normArch(a.docker.HostArch(ctx)); h != "" && h != arch {
		return fmt.Errorf("the host is %s, the cluster %s", h, arch)
	}
	i := strings.LastIndex(ref, ":")
	cctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := a.docker.ImagePull(cctx, ref[:i], ref[i+1:], "linux/"+arch); err != nil {
		return err
	}
	rc, err := a.docker.ImageSave(cctx, ref)
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeAtomic(local, rc, "")
}

// writeAtomic writes r to p through a temporary file, so a broken download never looks cached.
func writeAtomic(p string, r io.Reader, sum string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if sum != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), sum) {
		return fmt.Errorf("sha256 does not match")
	}
	return os.Rename(f.Name(), p)
}

// ccPutFile copies a cached file to a node as dir/name, unless the node has it at that size.
func (a *App) ccPutFile(ctx context.Context, n clusterCadetNode, local, dir, name string) bool {
	fi, err := os.Stat(local)
	if err != nil {
		return false
	}
	if out, err := a.ccExec(ctx, n, "stat -c %s "+shellQuote(dir+"/"+name)+" 2>/dev/null", nil, 20*time.Second); err == nil && strings.TrimSpace(out) == fmt.Sprint(fi.Size()) {
		return true
	}
	f, err := os.Open(local)
	if err != nil {
		return false
	}
	defer f.Close()
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg})
		if err == nil {
			_, err = io.Copy(tw, f)
		}
		if err == nil {
			err = tw.Close()
		}
		pw.CloseWithError(err)
	}()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := a.engCtx(cctx).PutArchiveStream(cctx, n.id, dir, pr); err != nil {
		log.Printf("add-on cache: copying %s to %s: %v", name, n.Host, err)
		return false
	}
	return true
}

// ccPutTar unpacks a cached tar (a harvested folder) into dir on a node.
func (a *App) ccPutTar(ctx context.Context, n clusterCadetNode, local, dir string) {
	f, err := os.Open(local)
	if err != nil {
		return
	}
	defer f.Close()
	a.ccExec(ctx, n, "mkdir -p "+shellQuote(dir), nil, 20*time.Second)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := a.engCtx(cctx).PutArchiveStream(cctx, n.id, dir, f); err != nil {
		log.Printf("add-on cache: restoring into %s on %s: %v", dir, n.Host, err)
	}
}

// ImageSave streams an image as a tar (docker save).
func (d *Docker) ImageSave(ctx context.Context, ref string) (io.ReadCloser, error) {
	resp, err := d.do(ctx, "GET", "/images/"+url.PathEscape(ref)+"/get", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		return nil, errBody("save image", resp)
	}
	return resp.Body, nil
}
