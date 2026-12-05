// Port of DSH packages/experimental/inspector/src/worker/server.ts and
// src/worker/entry.ts.
//
// DSH starts the Worker in a `node:worker_threads` thread whose entry validates
// the structured boot, reports readiness over its control port, and stops on a
// `shutdown` control message. ZeoKeel runs the same assembly in-process: the
// Worker is a value the Host owns, readiness is the constructor's return, and a
// `shutdown` control message becomes WorkerRuntime.Close (PARITY 偏差: 线程模型).

package inspector

import (
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// WorkerRuntime is the live Worker: its bound endpoint and its quiescent
// shutdown owner.
type WorkerRuntime struct {
	endpoint      EndpointInfo
	endpointOwn   *Endpoint
	sources       *SourceRegistry
	cordisTrees   *CordisTreeStore
	networkStore  *NetworkStore
	network       *NetworkDomain
	cordisDom     *CordisDomBackend
	realms        *InspectorRealmRegistry
	clientRuntime *ClientRuntimeRouter
	clientSources *ClientSourceRouter
	queries       *InspectorQueryRouter
	hostQueries   *InspectorQueryPeer
	unsubscribe   func()

	closeOnce sync.Once
	closed    error
}

// StartInspectorWorker assembles and starts the Worker-owned source registry,
// Runtime router, Network domain, Cordis projection, query router, and
// endpoint.
func StartInspectorWorker(config WorkerConfig, hostPort *MessagePort) (*WorkerRuntime, error) {
	networkStore := NewNetworkStore(NetworkStoreOptions{
		MaxRetainedRequests: config.MaxRetainedRequests,
		MaxJournalBytes:     config.MaxJournalBytes,
	})
	network := NewNetworkDomain(networkStore)
	cordisTrees := NewCordisTreeStore(CordisStoreOptions{
		MaxNodes:             config.MaxCordisNodes,
		MaxDisconnectedTrees: config.MaxDisconnectedCordisTrees,
	})
	sources := NewSourceRegistry([]RecordConsumer{networkStore, cordisTrees},
		config.MaxSourceFrameBytes, config.MaxSourceRecordsPerFrame)
	clientRuntime := NewClientRuntimeRouter(sources, config.ClientRuntimeTimeoutMs)
	clientSources := NewClientSourceRouter(sources, config.ClientRuntimeTimeoutMs,
		config.MaxClientSourceBytes, config.MaxSourceFrameBytes)
	realms := NewInspectorRealmRegistry(RealmHost{
		Realm: NewHostInspectorRealm("Host"), Clients: clientRuntime, Sources: clientSources,
	})
	cordisDom := NewCordisDomBackend(cordisTrees, "", false)
	reader := StaticCordisRuntimeTreeReader{Read: func() (CordisRuntimeTree, error) {
		return cordisTrees.ReadTree(), nil
	}}
	queries := NewInspectorQueryRouter(reader, config.MaxSourceFrameBytes)
	unsubscribeQueries := sources.SubscribeEvents(func(event SourceEvent) {
		if event.Type == SourceEventClosed {
			queries.Disconnect(event.Source)
		}
	})
	hostQueries := queries.Open(InspectorQueryPeerTransport{
		Send: func(frame QueryResponseFrame) { hostPort.Post(frame.Object()) },
		Close: func(int, string) {
			hostPort.Close()
		},
	})
	hostConnection := &SourceConnection{
		Kind: SourceKindHost,
		Send: func(frame WorkerToSourceFrame) {
			hostPort.Post(frame.Object())
			if frame.Accepted != nil {
				hostQueries.Accept(frame.Accepted.SourceID, frame.Accepted.Generation)
			}
		},
		Close: func(int, string) { hostPort.Close() },
	}
	hostPort.OnMessage(func(value sessionformat.Value) {
		if !hostQueries.Receive(value) {
			sources.Receive(hostConnection, value)
		}
	})
	hostPort.OnClose(func() {
		hostQueries.Close()
		sources.Disconnect(hostConnection, "Host source disconnected")
	})

	endpointOwn := NewEndpoint(config, sources, network, realms, cordisDom, reader, queries)
	info, err := endpointOwn.Start()
	if err != nil {
		hostQueries.Close()
		unsubscribeQueries()
		queries.Close()
		realms.Close()
		clientRuntime.Close()
		clientSources.Close()
		cordisDom.Close()
		network.Close()
		networkStore.Dispose()
		cordisTrees.Dispose()
		hostPort.Close()
		return nil, err
	}
	return &WorkerRuntime{
		endpoint: info, endpointOwn: endpointOwn, sources: sources, cordisTrees: cordisTrees,
		networkStore: networkStore, network: network, cordisDom: cordisDom, realms: realms,
		clientRuntime: clientRuntime, clientSources: clientSources, queries: queries,
		hostQueries: hostQueries, unsubscribe: unsubscribeQueries,
	}, nil
}

// Endpoint is the bound endpoint information.
func (w *WorkerRuntime) Endpoint() EndpointInfo { return w.endpoint }

// Close stops the endpoint and releases every Worker-owned resource.
func (w *WorkerRuntime) Close() error {
	w.closeOnce.Do(func() {
		if w.endpointOwn != nil {
			_ = w.endpointOwn.Close()
		}
		if w.network != nil {
			w.network.Close()
		}
		if w.networkStore != nil {
			w.networkStore.Dispose()
		}
		if w.cordisDom != nil {
			w.cordisDom.Close()
		}
		if w.realms != nil {
			w.realms.Close()
		}
		if w.clientRuntime != nil {
			w.clientRuntime.Close()
		}
		if w.clientSources != nil {
			w.clientSources.Close()
		}
		if w.hostQueries != nil {
			w.hostQueries.Close()
		}
		if w.sources != nil {
			w.sources.Close()
		}
		if w.unsubscribe != nil {
			w.unsubscribe()
		}
		if w.queries != nil {
			w.queries.Close()
		}
		if w.cordisTrees != nil {
			w.cordisTrees.Dispose()
		}
	})
	return w.closed
}
