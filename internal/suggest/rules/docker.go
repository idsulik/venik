package rules

import (
	"context"
	"fmt"
	"strings"

	"github.com/idsulik/venik/internal/docker"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// Docker reports `docker system df` reclaimable space (when the daemon is
// reachable) and the Docker Desktop disk image.
type Docker struct{}

// ID implements suggest.Rule.
func (Docker) ID() string { return "docker" }

// Title implements suggest.Titled.
func (Docker) Title() string { return "Docker reclaimable space and disk image" }

var dockerHow = map[string]struct{ safety, how, why string }{
	"Images":        {suggest.Review, "docker image prune -a", "Images not used by any container; they are pulled or rebuilt again when needed."},
	"Build Cache":   {suggest.Safe, "docker builder prune", "BuildKit cache; the next build is slower."},
	"Containers":    {suggest.Review, "docker container prune", "Stopped containers; their writable layers are lost."},
	"Local Volumes": {suggest.Risky, "docker volume prune", "Volumes not used by any container: they may hold databases or other data."},
}

// Check implements suggest.Rule.
func (Docker) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	var res []suggest.Suggestion
	rows, dfErr := docker.SystemDF(ctx, env.Run.Run)
	for _, r := range rows {
		h, ok := dockerHow[r.Type]
		if !ok || r.Reclaimable < env.MinSize {
			continue
		}
		rec := r.Reclaimable
		res = append(res, suggest.Suggestion{
			ID: "docker:" + strings.ToLower(strings.ReplaceAll(r.Type, " ", "-")), Title: "Docker " + strings.ToLower(r.Type), Label: strings.ToLower(r.Type),
			Paths: []string{}, Size: r.Size, Reclaimable: &rec, Safety: h.safety, Why: h.why, How: h.how,
			Evidence: []string{fmt.Sprintf("docker system df: %s, %d total, %d active, %s reclaimable", r.SizeText, r.TotalCount, r.Active, r.ReclaimText)},
		})
	}
	if env.OS() != "darwin" {
		return res, nil
	}
	for _, img := range docker.RawImages(env.Home) {
		if img.Allocated < env.MinSize {
			continue
		}
		ev := []string{fmt.Sprintf("allocated %s of apparent %s (sparse file)", size.Format(img.Allocated), size.Format(img.Apparent))}
		if dfErr != nil {
			ev = append(ev, "Docker daemon not reachable: start Docker Desktop for the images/containers/volumes breakdown")
		}
		res = append(res, suggest.Suggestion{
			ID: "docker:disk-image", Title: "Docker Desktop disk image", Paths: []string{img.Path},
			Size: img.Allocated, Safety: suggest.Risky,
			Why:      "Holds all Docker images, containers and volumes. " + docker.RawNote,
			How:      "prune inside Docker first (see other docker suggestions); to shrink the file: Docker Desktop > Settings > Resources > lower the disk usage limit (deletes all images, containers and volumes)",
			Evidence: ev,
		})
	}
	return res, nil
}
