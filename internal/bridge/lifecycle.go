package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/platform"
)

var openServiceManager = platform.OpenManager
var openServiceController = platform.OpenController

func (s *Service) serviceOptions() (platform.ManagerOptions, error) {
	executable, err := os.Executable()
	if err != nil {
		return platform.ManagerOptions{}, err
	}
	binary := filepath.Join(filepath.Dir(executable), "gateway-daemon")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	options := platform.ManagerOptions{Binary: binary, StateDir: s.StateDir, BuildID: BuildID}
	if runtime.GOOS == "windows" && options.LogPath == "" && options.StateDir != "" {
		options.LogPath = filepath.Join(options.StateDir, "login-daemon.log")
	}
	return options, nil
}

func (s *Service) serviceController() (platform.Controller, error) {
	options, err := s.serviceOptions()
	if err != nil {
		return nil, err
	}
	return openServiceController(platform.ControllerOptions{ManagerOptions: options, HelperPath: options.Binary})
}

type serviceStatusCache struct {
	mu           sync.Mutex
	wg           sync.WaitGroup
	ctx          context.Context
	cancel       context.CancelFunc
	doc          core.Document
	at           time.Time
	generation   uint64
	refreshing   bool
	closed       bool
	manager      uintptr
	controller   uintptr
	managerFn    func(platform.ManagerOptions) (platform.Manager, error)
	controllerFn func(platform.ControllerOptions) (platform.Controller, error)
}

func (c *serviceStatusCache) contextLocked() context.Context {
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithCancel(context.Background())
	}
	return c.ctx
}

func (s *Service) resetServiceStatusCache() {
	cache := &s.serviceCache
	cache.mu.Lock()
	cache.generation++
	cache.doc = nil
	cache.at = time.Time{}
	cache.mu.Unlock()
}

func (s *Service) closeServiceStatusCache() {
	cache := &s.serviceCache
	cache.mu.Lock()
	cache.closed = true
	cancel := cache.cancel
	cache.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	cache.wg.Wait()
}

func defaultServiceStatus() core.Document {
	return core.Document{"mode": "release", "state": "running", "buildId": BuildID,
		"windowIndependent": true, "loginStartup": "manual"}
}

func (s *Service) serviceStatus() core.Document {
	if s.StateDir == "" {
		return defaultServiceStatus()
	}
	manager := openServiceManager
	controller := openServiceController
	mp, cp := reflect.ValueOf(manager).Pointer(), reflect.ValueOf(controller).Pointer()
	cache := &s.serviceCache
	cache.mu.Lock()
	doc, at, refreshing := cache.doc, cache.at, cache.refreshing
	if cache.manager != mp || cache.controller != cp {
		cache.doc, doc = nil, nil
		cache.manager, cache.controller = mp, cp
		cache.managerFn, cache.controllerFn = manager, controller
		cache.generation++
	}
	ttl := s.serviceStatusTTL
	if ttl == 0 {
		ttl = 15 * time.Second
	}
	if !cache.closed && !refreshing && (doc == nil || time.Since(at) >= ttl) {
		generation := cache.generation
		ctx := cache.contextLocked()
		cache.managerFn, cache.controllerFn = manager, controller
		cache.refreshing = true
		if doc == nil {
			cache.mu.Unlock()
			return cloneDocument(s.refreshServiceStatus(ctx, generation, manager, controller))
		}
		cache.wg.Add(1)
		cache.mu.Unlock()
		go func() {
			defer cache.wg.Done()
			s.refreshServiceStatus(ctx, generation, manager, controller)
		}()
		return cloneDocument(doc)
	}
	cache.mu.Unlock()
	if doc == nil {
		return defaultServiceStatus()
	}
	return cloneDocument(doc)
}

func (s *Service) invalidateServiceStatus() {
	if s.StateDir == "" {
		return
	}
	manager := openServiceManager
	controller := openServiceController
	cache := &s.serviceCache
	cache.mu.Lock()
	cache.generation++
	cache.at = time.Time{}
	cache.manager = reflect.ValueOf(manager).Pointer()
	cache.controller = reflect.ValueOf(controller).Pointer()
	cache.managerFn = manager
	cache.controllerFn = controller
	if cache.closed || cache.refreshing {
		cache.mu.Unlock()
		return
	}
	cache.refreshing = true
	generation := cache.generation
	ctx := cache.contextLocked()
	cache.wg.Add(1)
	cache.mu.Unlock()
	go func() {
		defer cache.wg.Done()
		s.refreshServiceStatus(ctx, generation, manager, controller)
	}()
}

func (s *Service) refreshServiceStatus(parentCtx context.Context, generation uint64, manager func(platform.ManagerOptions) (platform.Manager, error),
	controller func(platform.ControllerOptions) (platform.Controller, error)) core.Document {
	cache := &s.serviceCache
	for {
		doc := s.probeServiceStatus(parentCtx, manager, controller)
		cache.mu.Lock()
		if cache.closed {
			cache.refreshing = false
			cache.mu.Unlock()
			return doc
		}
		if cache.generation != generation {
			generation = cache.generation
			parentCtx = cache.contextLocked()
			if cache.managerFn != nil {
				manager = cache.managerFn
			}
			if cache.controllerFn != nil {
				controller = cache.controllerFn
			}
			cache.mu.Unlock()
			continue
		}
		changed := !reflect.DeepEqual(cache.doc, doc)
		cache.doc, cache.at = doc, time.Now()
		cache.refreshing = false
		cache.mu.Unlock()
		if changed {
			s.InvalidateState("service")
		}
		return doc
	}
}

func (s *Service) probeServiceStatus(parentCtx context.Context, openManager func(platform.ManagerOptions) (platform.Manager, error),
	openController func(platform.ControllerOptions) (platform.Controller, error)) core.Document {
	state := defaultServiceStatus()
	options, err := s.serviceOptions()
	if err != nil {
		state["registrationState"] = "unavailable"
		state["registrationReason"] = core.ErrorCode(err)
		return state
	}
	manager, err := openManager(options)
	if err != nil {
		state["registrationState"] = "unavailable"
		state["registrationReason"] = core.ErrorCode(err)
		return state
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
	defer cancel()
	registered, err := manager.Status(ctx)
	state["registered"] = registered.Registered
	state["loginStartup"] = "manual"
	if registered.Enabled {
		state["loginStartup"] = "enabled"
	}
	state["serviceKind"] = registered.Kind
	state["registrationState"] = "ready"
	if registered.Stale {
		state["registrationState"] = "stale"
	}
	if err != nil {
		state["registrationState"] = "unavailable"
		state["registrationReason"] = core.ErrorCode(err)
	}
	if controller, controllerErr := openController(platform.ControllerOptions{ManagerOptions: options, HelperPath: options.Binary}); controllerErr == nil {
		if operation, ok, activeErr := controller.Active(ctx); activeErr == nil && ok {
			state["operation"] = operation
		}
	}
	return state
}

func (s *Service) lifecycleAction(ctx context.Context, in core.Document) (any, error) {
	controller, err := s.serviceController()
	if err != nil {
		return nil, err
	}
	action := core.String(in["action"])
	if action == "status-service" {
		state, err := controller.Status(ctx)
		return core.Document{"service": state}, err
	}
	if action == "read-service-operation" {
		operation, err := controller.Read(ctx, core.String(in["operationId"]))
		if err != nil {
			return nil, err
		}
		result := core.Document{"operation": operation, "operationId": operation.ID}
		if operation.State != nil {
			result["service"] = *operation.State
		}
		return result, nil
	}
	spec, ok := platform.OperationForAction(action)
	if !ok {
		return nil, errors.New("invalid_service_action")
	}
	operation, err := controller.Begin(ctx, spec)
	if err != nil && operation.ID == "" {
		return nil, err
	}
	s.invalidateServiceStatus()
	result := core.Document{"operation": operation, "operationId": operation.ID}
	if operation.State != nil {
		result["service"] = *operation.State
	}
	return result, nil
}
