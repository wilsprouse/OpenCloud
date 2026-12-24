package main

import (
	"fmt"
	"github.com/WavexSoftware/OpenCloud/api"
	computeapi "github.com/WavexSoftware/OpenCloud/api/compute"
	storageapi "github.com/WavexSoftware/OpenCloud/api/storage"
	"github.com/WavexSoftware/OpenCloud/service_ledger"
	"github.com/WavexSoftware/OpenCloud/utils"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Get the origin from the request
		origin := r.Header.Get("Origin")

		// Browsers only send the Origin header for cross-origin requests.
		// When nginx serves both the frontend and proxies API requests on the same host:port,
		// browsers treat these as same-origin requests and don't include the Origin header.
		// Therefore, requests without an Origin header are from nginx (production) or same-origin.

		if origin == "" {
			// Same-origin request (from nginx proxy in production)
			// No CORS headers needed - browser already allows same-origin requests
		} else {
			// For requests with an Origin header, we need to validate and set CORS headers
			// We allow requests from the same host on ports 80 (nginx), 3000 (direct frontend), or 443 (https)
			// This prevents arbitrary external sites from making requests while allowing
			// legitimate access from the frontend served by this server

			allowed := isAllowedOrigin(origin, r.Host)

			if allowed {
				// Allow the request with CORS headers
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

				// Handle preflight request
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			} else {
				// Unauthorized origin - reject the request
				w.WriteHeader(http.StatusForbidden)
				w.Write([]byte("CORS policy: origin not allowed"))
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// isAllowedOrigin checks if the origin is from the same host on an allowed port (80, 3000, or 443)
func isAllowedOrigin(origin string, requestHost string) bool {
	// Parse the origin URL
	originURL, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Extract host from origin (without port)
	originHost := originURL.Hostname()

	// Extract host from request using standard library (handles IPv6 correctly)
	requestHostname, _, err := net.SplitHostPort(requestHost)
	if err != nil {
		// If there's no port, use the whole string as hostname
		requestHostname = requestHost
	}

	// Verify the origin is from the same host or is trusted
	// This ensures only requests from frontends served by this server are allowed

	// Extract host from request to check if it's localhost
	isRequestLocalhost := isLocalhost(requestHostname)

	// IMPORTANT: If the request comes TO localhost, trust it
	// This handles Next.js rewrites where the frontend at http://IP:3000 rewrites
	// API requests to http://localhost:3030, causing Origin != Host mismatch
	//
	// Security: This is safe because:
	// 1. The backend ONLY listens on localhost:3030 (not on external interfaces)
	// 2. Only local processes (nginx, Next.js) can reach localhost:3030
	// 3. External attackers cannot directly access localhost:3030
	// 4. Port validation (80, 3000, 443) still applies (see lines 104-113 below)
	//
	// Note: In containerized environments, ensure proper network configuration
	// to maintain localhost isolation
	if isRequestLocalhost {
		// Request is to localhost (via Next.js rewrite or nginx proxy)
		// Allow any origin on valid ports (validated below)
	} else if originHost == requestHostname {
		// Exact hostname match (e.g., both are the same IP or domain) - allow
	} else {
		// Hostname mismatch and not to localhost - reject
		return false
	}

	// Get the port from origin (defaults to 80 for http, 443 for https)
	port := originURL.Port()
	if port == "" {
		if originURL.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}

	// Allow specific ports where the frontend is accessible:
	// - 80: nginx reverse proxy (production)
	//       Note: If using HTTPS, configure nginx to redirect HTTP to HTTPS
	// - 3000: direct Next.js frontend access (development/fallback)
	// - 443: nginx with HTTPS (production with SSL)
	return port == "80" || port == "3000" || port == "443"
}

// isLocalhost checks if a hostname is a localhost variant
// Note: url.URL.Hostname() automatically strips brackets from IPv6 addresses,
// so we only need to check '::1' without brackets
func isLocalhost(hostname string) bool {
	// Normalize to lowercase for case-insensitive comparison
	h := strings.ToLower(hostname)
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func main() {
	// Initialize .opencloud directory structure
	if err := utils.InitializeOpenCloudDirectories(); err != nil {
		log.Fatalf("Failed to initialize OpenCloud directories: %v", err)
	}
	fmt.Println("OpenCloud directories initialized successfully")

	// Initialize service ledger with default services
	if err := service_ledger.InitializeServiceLedger(); err != nil {
		log.Fatalf("Failed to initialize service ledger: %v", err)
	}
	fmt.Println("Service ledger initialized successfully")

	mux := http.NewServeMux()

	// Public routes - no authentication required
	publicRoutes := []string{
		"/user/login",
		"/user/get-auth/",
	}

	mux.HandleFunc("/user/login", api.Login)
	mux.HandleFunc("/user/get-auth/", api.RefreshAuth)

	// Protected routes - require valid JWT access token or CLI token
	protectedRoutes := []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/get-server-metrics", api.GetSystemMetrics},
		{"/get-containers", computeapi.GetContainers},
		{"/get-images", storageapi.GetContainerRegistry},
		{"/list-blob-buckets", storageapi.ListBlobBuckets},
		{"/get-blobs", storageapi.GetBlobBuckets},
		{"/create-bucket", storageapi.CreateBucket},
		{"/upload-object", storageapi.UploadObject},
		{"/delete-object", storageapi.DeleteObject},
		{"/delete-bucket", storageapi.DeleteBucket},
		{"/download-object", storageapi.DownloadObject},
		{"/rename-bucket", storageapi.RenameBucket},
		{"/list-container-mount-buckets", storageapi.ListContainerMountBuckets},
		{"/list-functions", computeapi.ListFunctions},
		{"/invoke-function", computeapi.InvokeFunction},
		{"/create-function", computeapi.CreateFunction},
		{"/delete-function", computeapi.DeleteFunction},
		{"/get-function/", computeapi.GetFunction},
		{"/update-function/", computeapi.UpdateFunction},
		{"/get-function-logs/", computeapi.GetFunctionLogs},
		{"/get-service-status", service_ledger.GetServiceStatusHandler},
		{"/enable-service", service_ledger.EnableServiceHandler},
		{"/enable-service-stream", service_ledger.EnableServiceStreamHandler},
		{"/sync-pipelines", service_ledger.SyncPipelinesHandler},
		{"/sync-functions", service_ledger.SyncFunctionsHandler},
		{"/create-pipeline", api.CreatePipeline},
		{"/get-pipelines", api.GetPipelines},
		{"/get-pipeline/", api.GetPipeline},
		{"/update-pipeline/", api.UpdatePipeline},
		{"/delete-pipeline/", api.DeletePipeline},
		{"/run-pipeline/", api.RunPipeline},
		{"/stop-pipeline/", api.StopPipeline},
		{"/get-pipeline-logs/", api.GetPipelineLogs},
		{"/build-image", storageapi.BuildImage},
		{"/build-image-stream", storageapi.BuildImageStream},
		{"/delete-image", storageapi.DeleteImage},
		{"/pull-image", storageapi.PullImage},
		{"/pull-image-stream", storageapi.PullImageStream},
		{"/get-image", storageapi.GetImage},
		{"/get-image-logs", storageapi.GetImageLogs},
		{"/delete-container", computeapi.DeleteContainer},
		{"/get-container", computeapi.GetContainer},
		{"/container-logs", computeapi.GetContainerLogs},
		{"/containers/", computeapi.ContainerAction},
		{"/pull-and-run", computeapi.PullAndRun},
		{"/pull-and-run-stream", computeapi.PullAndRunStream},
		{"/update-container", computeapi.UpdateContainer},
		{"/get-instance-domain", api.GetInstanceDomainHandler},
		{"/set-instance-domain", api.SetInstanceDomainHandler},
		{"/get-ssl-status", api.GetSSLStatusHandler},
		{"/configure-ssl", api.ConfigureSSLHandler},
		{"/generate-cli-token", api.GenerateCLITokenHandler},
		{"/list-cli-tokens", api.ListCLITokensHandler},
		{"/revoke-cli-token/", api.RevokeCLITokenHandler},
		{"/list-gateway-routes", api.ListGatewayRoutes},
		{"/create-gateway-route", api.CreateGatewayRoute},
		{"/update-gateway-route/", api.UpdateGatewayRoute},
		{"/delete-gateway-route/", api.DeleteGatewayRoute},
		{"/", api.HandleGatewayRoutes},
	}

	// Register protected routes with both session auth and CLI token auth
	for _, route := range protectedRoutes {
		// Wrap each handler with session auth first (validates JWT), then CLI token auth
		// This allows either a valid JWT or a valid CLI token to pass through
		handler := api.WithSessionOrCLIAuth(route.handler)
		mux.HandleFunc(route.path, handler)
	}

	_ = publicRoutes // publicRoutes is used to document which routes are public

	// Wrap all routes with CORS middleware
	handler := withCORS(mux)

	fmt.Println("Server running on localhost:3030")
	// IMPORTANT: Only listen on localhost for security
	// External access should go through nginx (port 80/443) or Next.js (port 3000)
	http.ListenAndServe("localhost:3030", handler)
}
