package wsinfo

import (
	"context"

	"apothecary/internal/ports/envport"
)

// buildCacheCtrl resolves a project to its provisioner's build-cache
// controller. ErrBuildCacheOff when the provisioner has none — a k8s or remote
// provisioner may cache elsewhere, or not at all.
// It returns the project id alongside: the gateway that holds the cache is
// keyed by it (the same value Provision stamped on the run's EnvSpec).
func (s *Service) buildCacheCtrl(ctx context.Context, projectID string) (envport.BuildCacheController, string, func(), error) {
	res, err := s.Resolver.Resolve(ctx, projectID)
	if err != nil {
		return nil, "", nil, err
	}
	ctrl, ok := res.Envp.(envport.BuildCacheController)
	if !ok {
		res.Close()
		return nil, "", nil, ErrBuildCacheOff
	}
	return ctrl, res.ProjectID, res.Close, nil
}

// BuildCache reports what the project's devcontainer build cache holds. The
// cache is per project and outlives its runs: it is what stops every run
// rebuilding the image into its own throwaway daemon.
func (s *Service) BuildCache(ctx context.Context, projectID string) (envport.BuildCacheInfo, error) {
	ctrl, project, release, err := s.buildCacheCtrl(ctx, projectID)
	if err != nil {
		return envport.BuildCacheInfo{}, err
	}
	defer release()
	return ctrl.BuildCache(ctx, project)
}

// ClearBuildCache empties it. Safe by construction — the next build refills it,
// so the cost of clearing when you did not need to is one slow build.
func (s *Service) ClearBuildCache(ctx context.Context, projectID string) error {
	ctrl, project, release, err := s.buildCacheCtrl(ctx, projectID)
	if err != nil {
		return err
	}
	defer release()
	return ctrl.ClearBuildCache(ctx, project)
}

// folderCacheCtrl resolves a project to its provisioner's folder-cache
// controller; ErrFolderCachesOff when it has none.
func (s *Service) folderCacheCtrl(ctx context.Context, projectID string) (envport.FolderCacheController, string, func(), error) {
	res, err := s.Resolver.Resolve(ctx, projectID)
	if err != nil {
		return nil, "", nil, err
	}
	ctrl, ok := res.Envp.(envport.FolderCacheController)
	if !ok {
		res.Close()
		return nil, "", nil, ErrFolderCachesOff
	}
	return ctrl, res.ProjectID, res.Close, nil
}

// FolderCaches reports what the project's gateway keeps of its cached
// folders: each one's size, what saved it, its hits and misses.
func (s *Service) FolderCaches(ctx context.Context, projectID string) (envport.FolderCaches, error) {
	ctrl, project, release, err := s.folderCacheCtrl(ctx, projectID)
	if err != nil {
		return envport.FolderCaches{}, err
	}
	defer release()
	return ctrl.FolderCaches(ctx, project)
}

// ClearFolderCache deletes one cached folder ("" all of them): the next
// clean run saves it afresh, so clearing costs one slower setup.
func (s *Service) ClearFolderCache(ctx context.Context, projectID, name string) error {
	ctrl, project, release, err := s.folderCacheCtrl(ctx, projectID)
	if err != nil {
		return err
	}
	defer release()
	return ctrl.ClearFolderCache(ctx, project, name)
}
