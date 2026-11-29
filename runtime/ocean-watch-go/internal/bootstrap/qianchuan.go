package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	credentialadapter "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/credentials"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/filesystem"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/oceanengine"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/officialmcp"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/python"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/sqlite"
	adapterworkmetadata "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/workmetadata"
	authapplication "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/auth"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/f2config"
	applicationofficial "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/official"
	sharedplans "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/plans"
	applicationqianchuan "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/plans/qianchuan"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/policy"
	applicationqianchuanread "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/qianchuan"
	applicationreports "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/reports"
	applicationtemplates "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/templates"
	applicationworkmetadata "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application/workmetadata"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/contracts"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/platform/requestcontrol"
	platformretry "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/platform/retry"
	portofficial "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/ports/official"
	portqianchuan "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/ports/qianchuan"
	portreports "github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/ports/reports"
)

type QianchuanOptions struct {
	Policy               *policy.Instance
	OfficialBackend      portofficial.Backend
	ManagedAccounts      applicationofficial.ManagedAccountReader
	Config               applicationqianchuan.CommandConfigReader
	StateRoot            string
	CredentialStore      authapplication.CredentialStore
	Links                applicationqianchuan.WorkLinkResolver
	OwnerHints           applicationqianchuan.OwnerHintCache
	Bindings             applicationqianchuan.PlanBindingStore
	Authorizations       authapplication.AuthorizationStore
	RefreshLocker        authapplication.RefreshLocker
	OAuth                authapplication.OAuthAdapter
	ClientFactory        *oceanengine.ClientFactory
	HTTPClient           *http.Client
	PythonResolver       python.Resolver
	PluginRoot           string
	Reader               portqianchuan.Reader
	BatchReader          portqianchuan.Reader
	Writer               portqianchuan.Writer
	Credentials          sharedplans.CredentialProvider
	Locker               sharedplans.AdvertiserLocker
	Tokens               authapplication.TokenProvider
	Retry                platformretry.Policy
	Now                  func() time.Time
	Submit               bool
	OnlineRead           bool
	BatchReadConcurrency int
	Journals             sharedplans.JournalStore
	RuntimeVersion       string
}

type QianchuanRuntime struct {
	Policy     policy.Instance
	Official   applicationofficial.Service
	Tasks      applicationofficial.Tasks
	Close      func() error
	Preflights applicationqianchuan.CommandService
	Reads      applicationqianchuanread.Service
	Reports    applicationreports.Service
	Auth       authapplication.QueryService
}

func NewQianchuanRuntime(options QianchuanOptions) (QianchuanRuntime, error) {
	instance := policy.Default()
	if options.Policy != nil {
		instance = *options.Policy
	} else if options.Config != nil {
		config, err := options.Config.Read(context.Background())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return QianchuanRuntime{}, err
		}
		if err == nil {
			instance, err = policy.FromConfig(config)
			if err != nil {
				return QianchuanRuntime{}, err
			}
		}
	}
	factory := options.ClientFactory
	var err error
	if factory == nil {
		factory, err = oceanengine.NewClientFactory(oceanengine.FactoryOptions{
			SharedQianchuanControl: filesystem.QianchuanRequestController{Root: options.StateRoot},
		})
		if err != nil {
			return QianchuanRuntime{}, err
		}
	}
	authorizations := options.Authorizations
	if authorizations == nil {
		authorizations = filesystem.AuthorizationStore{Root: options.StateRoot}
	}
	refreshLocker := options.RefreshLocker
	if refreshLocker == nil {
		refreshLocker = filesystem.RefreshLocker{StateRoot: options.StateRoot}
	}
	oauth := options.OAuth
	if oauth == nil {
		oauth = oceanengine.OAuthAdapter{Factory: factory}
	}
	tokens := options.Tokens
	if tokens == nil {
		tokens = &authapplication.TokenManager{
			Credentials: options.CredentialStore, Authorizations: authorizations,
			Locks: refreshLocker, OAuth: oauth, Now: options.Now,
		}
	}
	reader := options.Reader
	if reader == nil {
		reader = oceanengine.QianchuanReadAdapter{Factory: factory, Retry: options.Retry}
	}
	batchReader := options.BatchReader
	if batchReader == nil && options.Reader != nil {
		batchReader = options.Reader
	}
	if batchReader == nil {
		readFactory := factory
		if options.BatchReadConcurrency > 0 {
			readFactory, err = newQianchuanBatchReadFactory(options.BatchReadConcurrency, options.StateRoot)
			if err != nil {
				return QianchuanRuntime{}, err
			}
		}
		batchReader = oceanengine.QianchuanReadAdapter{Factory: readFactory, Retry: options.Retry}
	}
	reportReader := oceanengine.QianchuanReportAdapter{Factory: factory, Retry: options.Retry}
	commandOptions := options
	commandOptions.Policy = &instance
	commandOptions.ClientFactory = factory
	commandOptions.Authorizations = authorizations
	commandOptions.RefreshLocker = refreshLocker
	commandOptions.OAuth = oauth
	commandOptions.Tokens = tokens
	commandOptions.Reader = batchReader
	commandOptions.OnlineRead = true
	preflights, err := NewQianchuanCommandService(commandOptions)
	if err != nil {
		return QianchuanRuntime{}, err
	}
	templateQuery := applicationtemplates.Query{Store: options.Config, Policy: &instance}
	var reportsReader portreports.QianchuanReader = reportReader
	var unifiedReader portreports.QianchuanUnifiedReader = reportReader
	backend := options.OfficialBackend
	closeClient := func() error { return nil }
	if backend == nil {
		client := officialmcp.NewClient(filesystem.OfficialReadController{Advertisers: filesystem.QianchuanRequestController{Root: options.StateRoot}})
		backend, closeClient = client, client.Close
	}
	official := applicationofficial.Service{Policy: instance, Authorizations: authorizations, Tokens: tokens, Backend: backend, AppTokens: &oceanengine.OfficialAppTokens{Credentials: options.CredentialStore, Factory: factory}, Now: options.Now}
	if options.StateRoot != "" {
		official.CursorKey = officialCursorKey(options.StateRoot)
	}
	links := applicationworkmetadata.Resolver{Links: adapterworkmetadata.DouyinRedirectResolver{Client: options.HTTPClient}, Metadata: adapterworkmetadata.F2Resolver{Python: options.PythonResolver, Directory: options.PluginRoot, Cookie: (f2config.Settings{Store: credentialadapter.SystemStore{}}).Cookie}}
	accounts := options.ManagedAccounts
	if accounts == nil {
		if config, ok := options.Config.(filesystem.ManagedConfigStore); ok {
			accounts = filesystem.AccountStore{Path: config.Path}
		}
	}
	return QianchuanRuntime{
		Policy: instance, Official: official, Close: closeClient,
		Tasks:      applicationofficial.Tasks{Queries: official, Accounts: accounts, Materials: applicationofficial.WorkLocator{Queries: official, Links: links, Reader: batchReader}},
		Preflights: preflights,
		Reads: applicationqianchuanread.Service{
			Tokens: policy.Tokens{Instance: instance, Provider: tokens, Required: []string{"qianchuan"}, Authorizations: authorizations}, Reader: reader, Templates: templateQuery, Now: options.Now,
		},
		Reports: applicationreports.Service{
			Tokens: policy.Tokens{Instance: instance, Provider: tokens, Required: []string{"qianchuan", "reports"}, Authorizations: authorizations}, Reader: reportsReader, UnifiedReader: unifiedReader, Now: options.Now,
		},
		Auth: authapplication.QueryService{
			Credentials: options.CredentialStore, Authorizations: authorizations,
		},
	}, nil
}

func newQianchuanBatchReadFactory(concurrency int, stateRoot string) (*oceanengine.ClientFactory, error) {
	return oceanengine.NewClientFactory(oceanengine.FactoryOptions{
		RequestLimits: requestcontrol.Limits{
			AuthorizationConcurrency:          concurrency,
			EndpointConcurrency:               concurrency,
			QianchuanAuthorizationConcurrency: concurrency,
		},
		SharedQianchuanControl: filesystem.QianchuanRequestController{Root: stateRoot},
	})
}

func NewQianchuanCommandService(options QianchuanOptions) (applicationqianchuan.CommandService, error) {
	instance := policy.Default()
	if options.Policy != nil {
		instance = *options.Policy
	}
	minimum := contracts.QueryModePlan
	if options.Submit {
		minimum = contracts.QueryModeExecute
	}
	service := applicationqianchuan.CommandService{
		Config: options.Config, Links: options.Links,
		Journals: options.Journals, Now: options.Now,
	}
	if service.Journals == nil {
		service.Journals = sqlite.SQLiteJournalStore{
			Path: filepath.Join(options.StateRoot, "ocean-watch.db"), RuntimeVersion: options.RuntimeVersion,
			Legacy: filesystem.OperationJournalStore{Root: options.StateRoot},
		}
	}
	if !options.OnlineRead && !options.Submit {
		return service, nil
	}
	factory := options.ClientFactory
	readFactory := factory
	var err error
	if factory == nil && (options.Reader == nil || options.Writer == nil) {
		factory, err = oceanengine.NewClientFactory(oceanengine.FactoryOptions{
			SharedQianchuanControl: filesystem.QianchuanRequestController{Root: options.StateRoot},
		})
		if err != nil {
			return applicationqianchuan.CommandService{}, err
		}
		readFactory = factory
		if options.BatchReadConcurrency > 0 {
			readFactory, err = newQianchuanBatchReadFactory(options.BatchReadConcurrency, options.StateRoot)
			if err != nil {
				return applicationqianchuan.CommandService{}, err
			}
		}
	}
	authorizations := options.Authorizations
	if authorizations == nil {
		authorizations = filesystem.AuthorizationStore{Root: options.StateRoot}
	}
	refreshLocker := options.RefreshLocker
	if refreshLocker == nil {
		refreshLocker = filesystem.RefreshLocker{StateRoot: options.StateRoot}
	}
	oauth := options.OAuth
	if oauth == nil {
		oauth = oceanengine.OAuthAdapter{Factory: factory}
	}
	tokens := options.Tokens
	if tokens == nil {
		tokens = &authapplication.TokenManager{
			Credentials: options.CredentialStore, Authorizations: authorizations,
			Locks: refreshLocker, OAuth: oauth, Now: options.Now,
		}
	}
	tokens = policy.Tokens{Instance: instance, Provider: tokens, Required: []string{"qianchuan"}, Minimum: minimum, Authorizations: authorizations}
	credentials := options.Credentials
	if credentials == nil {
		credentials = sharedplans.TokenCredentialProvider{Tokens: tokens}
	}
	locker := options.Locker
	if locker == nil {
		locker = filesystem.AdvertiserLockStore{Root: options.StateRoot}
	}
	reader := options.Reader
	if reader == nil {
		reader = oceanengine.QianchuanReadAdapter{Factory: readFactory, Retry: options.Retry}
	}
	writer := options.Writer
	if writer == nil {
		writer = oceanengine.QianchuanWriteAdapter{Factory: factory}
	}
	service.Tokens = tokens
	if service.Links == nil {
		service.Links = applicationworkmetadata.Resolver{
			Links: adapterworkmetadata.DouyinRedirectResolver{Client: options.HTTPClient},
			Metadata: adapterworkmetadata.F2Resolver{
				Python: options.PythonResolver, Directory: options.PluginRoot,
				Cookie: (f2config.Settings{Store: credentialadapter.SystemStore{}}).Cookie,
			},
		}
	}
	service.OwnerHints = options.OwnerHints
	if service.OwnerHints == nil {
		service.OwnerHints = filesystem.QianchuanOwnerHintCache{
			Path: filepath.Join(options.StateRoot, "cache", "qianchuan-work-owners.json"), Now: options.Now,
		}
	}
	service.Verifier = applicationqianchuan.WorkVerifier{Reader: reader}
	service.Locks = locker
	bindings := options.Bindings
	if bindings == nil {
		bindings = filesystem.QianchuanPlanBindingStore{Root: options.StateRoot}
	}
	reconciler := applicationqianchuan.CurrentDayReconciler{Reader: reader, Bindings: bindings, Now: options.Now}
	guard := sharedplans.GuardedExecutor{Credentials: credentials, Locks: locker, Now: options.Now, RuntimeVersion: options.RuntimeVersion}
	service.Create = applicationqianchuan.CreateExecutor{Guard: guard, Writer: writer, Reconciler: reconciler}
	service.Batch = applicationqianchuan.BatchService{
		Guard: guard, Reader: reader, Writer: writer, Reconciler: reconciler, Bindings: bindings, Now: options.Now,
	}
	service.Remove = applicationqianchuan.RemoveExecutor{Guard: guard, Reader: reader, Writer: writer}
	return service, nil
}
