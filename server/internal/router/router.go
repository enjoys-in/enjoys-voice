package router

import (
	"os"
	"strings"

	"github.com/enjoys-in/enjoys-voice/api/internal/handler"
	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
	"github.com/gin-gonic/gin"
)

type Handlers struct {
	Auth           *handler.AuthHandler
	User           *handler.UserHandler
	Settings       *handler.SettingsHandler
	SystemSettings *handler.SystemSettingsHandler
	Call           *handler.CallHandler
	Block          *handler.BlockHandler
	Forwarding     *handler.ForwardingHandler
	Sound          *handler.SoundHandler
	Ivr            *handler.IvrHandler
	Audit          *handler.AuditHandler
	Voicemail      *handler.VoicemailHandler
	Recording      *handler.RecordingHandler
	Rate           *handler.RateHandler
	CallerID       *handler.CallerIDHandler
	Balance        *handler.BalanceHandler
	Trunk          *handler.TrunkHandler
	APIKey         *handler.APIKeyHandler
	Connector      *handler.ConnectorHandler
	Schedule       *handler.ScheduleHandler
	Contact        *handler.ContactHandler
	RoutingRule    *handler.RoutingRuleHandler
	CallQueue      *handler.CallQueueHandler
	RingGroup      *handler.RingGroupHandler
	FollowMe       *handler.FollowMeHandler
	BlockedCaller  *handler.BlockedCallerHandler
	Conference     *handler.ConferenceHandler
	Park           *handler.ParkHandler
	Webhook        *handler.WebhookHandler
	AiAgent        *handler.AiAgentHandler
	Edge           *handler.EdgeHandler
	Tts            *handler.TtsHandler
	Transcript     *handler.TranscriptHandler
	SMSRelay       *handler.SMSRelayHandler
	Push           *handler.PushHandler
	System         *handler.SystemHandler
	Widget         *handler.WidgetHandler
	CloudTrunk     *handler.CloudTrunkHandler
}

func Setup(r *gin.Engine, h *Handlers, tm *token.Manager, admins map[string]bool, internalKey string) {
	r.Use(middleware.CORS())

	// Reply with the standard { success, message, data } envelope for unknown
	// routes / methods instead of gin's plain-text "404 page not found".
	// HandleMethodNotAllowed makes a wrong method on a known path surface as 405
	// (NoMethod) rather than a generic 404.
	r.HandleMethodNotAllowed = true
	r.NoRoute(func(c *gin.Context) {
		response.NotFound(c, "Route not found: "+c.Request.Method+" "+c.Request.URL.Path)
	})
	r.NoMethod(func(c *gin.Context) {
		response.MethodNotAllowed(c, "Method not allowed: "+c.Request.Method+" "+c.Request.URL.Path)
	})

	// Go API is mounted under /api/g so a single domain can route both backends
	// via Caddy ( /api/g/* -> Go, /api/n/* -> Node ). In dev the port (3003) also
	// separates it, so the prefix is consistent in both environments.
	api := r.Group("/api/g")
	{
		// Health (no auth)
		api.GET("/health", func(c *gin.Context) {
			response.OK(c, gin.H{"status": "ok", "service": "enjoys-voice-api"})
		})

		// Auth (no auth required)
		api.POST("/auth", h.Auth.Login)
		api.POST("/auth/login", h.Auth.Login)
		api.POST("/auth/signup", h.Auth.Signup)
		api.POST("/auth/refresh", h.Auth.Refresh)
		// Passwordless / verified flows: request a code, then verify it to sign up
		// (mobile-verified) or log in (mobile + OTP, no password).
		api.POST("/auth/otp/request", h.Auth.RequestOTP)
		api.POST("/auth/signup/verify", h.Auth.SignupVerify)
		api.POST("/auth/login/otp", h.Auth.LoginOTP)
		// Android SMS relay device (bearer SMS_RELAY_TOKEN, WebSocket).
		api.GET("/sms-relay/ws", h.SMSRelay.Connect)
		// Logout clears the httpOnly auth cookies. Public on purpose: an expired
		// session must still be able to tear its cookies down.
		api.POST("/auth/logout", h.Auth.Logout)

		// Public branding/customization read so the login screen can theme itself
		// before a session exists. Writes are admin-gated under the protected group.
		api.GET("/system-settings", h.SystemSettings.Get)

		// Click-to-call widget: publishable key (browser) or secret key (backend).
		widget := api.Group("/widget", h.Widget.Limit)
		widget.POST("/config", h.Widget.Config)
		widget.POST("/session", h.Widget.Session)
		widget.POST("/token", h.Widget.Token)
		widget.POST("/callback", h.Widget.Callback)

		// Protected routes
		protected := api.Group("")
		protected.Use(middleware.AuthMiddleware(tm))
		{
			// Per-route authorization guards (run after AuthMiddleware):
			//   admin       — caller must be in ADMIN_EXTENSIONS
			//   selfOrAdmin — :ext must be the caller's own extension, or admin
			admin := middleware.RequireAdmin(admins)
			selfOrAdmin := middleware.RequireSelfOrAdmin(admins)

			// Stamp is_admin on every protected request so role-adaptive
			// handlers (admin = global view, user = own data) can branch via
			// middleware.IsAdmin without each one needing the admins map.
			protected.Use(middleware.AdminFlag(admins))

			// Current-session profile / validator (UI calls this on boot).
			protected.GET("/auth/me", h.Auth.Me)
			protected.PATCH("/auth/me", h.Auth.UpdateMe)
			protected.POST("/auth/me/sip-password", h.Auth.RotateSipPassword)
			// Devices to wake for the signed-in user's incoming calls.
			protected.POST("/push/register", h.Push.Register)
			protected.POST("/push/unregister", h.Push.Unregister)

			// Live system views: directory with presence, live call metrics,
			// and (admin) call-engine health and configuration.
			protected.GET("/directory", h.System.Directory)
			protected.GET("/metrics", h.System.Metrics)
			protected.GET("/system/health", admin, h.System.Health)

			// Cloud PSTN providers' REST APIs (admin): status, and placing
			// billable calls, texts and audio streams.
			protected.GET("/cloud-trunks", admin, h.CloudTrunk.List)
			protected.GET("/cloud-trunks/:provider", admin, h.CloudTrunk.Get)
			protected.POST("/cloud-trunks/:provider/originate", admin, h.CloudTrunk.Originate)
			protected.POST("/cloud-trunks/:provider/sms", admin, h.CloudTrunk.SMS)
			protected.POST("/cloud-trunks/:provider/stream", admin, h.CloudTrunk.Stream)
			protected.GET("/system/config", admin, h.System.Config)

			protected.GET("/lookup/:phone", h.User.Lookup)

			// IVR flow builder persistence
			protected.GET("/ivr/flows", h.Ivr.List)
			protected.POST("/ivr/flows", h.Ivr.Save)
			protected.GET("/ivr/flows/:id", h.Ivr.Get)
			protected.PUT("/ivr/flows/:id", h.Ivr.Save)
			protected.DELETE("/ivr/flows/:id", h.Ivr.Delete)

			// Outbound integration connectors (email / webhook) the IVR builder
			// can trigger. Secrets are redacted on read.
			protected.GET("/connectors", h.Connector.List)
			protected.POST("/connectors", h.Connector.Create)
			protected.GET("/connectors/:id", h.Connector.Get)
			protected.PUT("/connectors/:id", h.Connector.Update)
			protected.DELETE("/connectors/:id", h.Connector.Delete)

			// Personal address book. Strictly owner-scoped — a user only ever
			// lists/reads/edits/deletes the contacts they created.
			protected.GET("/contacts", h.Contact.List)
			protected.POST("/contacts", h.Contact.Create)
			protected.GET("/contacts/:id", h.Contact.Get)
			protected.PUT("/contacts/:id", h.Contact.Update)
			protected.DELETE("/contacts/:id", h.Contact.Delete)

			// Per-user inbound call-routing rules. Self-service and strictly
			// owner-scoped — a user only ever lists/reads/edits/deletes the
			// rules they created (no admin intervention). A rule routes the
			// user's inbound calls to an IVR flow, another extension, a PSTN
			// number, or voicemail.
			protected.GET("/routing-rules", h.RoutingRule.List)
			protected.POST("/routing-rules", h.RoutingRule.Create)
			protected.GET("/routing-rules/:id", h.RoutingRule.Get)
			protected.PUT("/routing-rules/:id", h.RoutingRule.Update)
			protected.DELETE("/routing-rules/:id", h.RoutingRule.Delete)

			// Call queues (ACD): any signed-in user may list them (IVR builder
			// picker); changes and history are admin-only.
			protected.GET("/queues", h.CallQueue.List)
			protected.GET("/queues/stats", admin, h.CallQueue.Stats)
			protected.POST("/queues", admin, h.CallQueue.Create)
			protected.GET("/queues/:id", admin, h.CallQueue.Get)
			protected.PUT("/queues/:id", admin, h.CallQueue.Update)
			protected.DELETE("/queues/:id", admin, h.CallQueue.Delete)

			// Ring groups (admin; listing open to every user for routing
			// rules) and the company-wide block list (admin).
			protected.GET("/ring-groups", h.RingGroup.List)
			protected.POST("/ring-groups", admin, h.RingGroup.Create)
			protected.GET("/ring-groups/:id", admin, h.RingGroup.Get)
			protected.PUT("/ring-groups/:id", admin, h.RingGroup.Update)
			protected.DELETE("/ring-groups/:id", admin, h.RingGroup.Delete)
			protected.GET("/blocked-callers", admin, h.BlockedCaller.List)
			protected.POST("/blocked-callers", admin, h.BlockedCaller.Add)
			protected.DELETE("/blocked-callers/:id", admin, h.BlockedCaller.Remove)

			// Conferences (admin): live rooms and controls, booked rooms,
			// recordings.
			protected.GET("/conferences/live", admin, h.Conference.Live)
			protected.POST("/conferences/live/:room/control", admin, h.Conference.Control)
			protected.GET("/conferences/scheduled", admin, h.Conference.ListScheduled)
			protected.POST("/conferences/scheduled", admin, h.Conference.Schedule)
			protected.PUT("/conferences/scheduled/:id", admin, h.Conference.UpdateScheduled)
			protected.DELETE("/conferences/scheduled/:id", admin, h.Conference.DeleteScheduled)
			protected.GET("/conferences/recordings", admin, h.Conference.Recordings)
			protected.GET("/conferences/recordings/:id/audio", admin, h.Conference.RecordingAudio)
			protected.DELETE("/conferences/recordings/:id", admin, h.Conference.DeleteRecording)

			// Calls waiting in the park lot; anyone may pick one up.
			protected.GET("/park", h.Park.List)

			// Per-user outbound call-event webhooks. Self-service and strictly
			// owner-scoped — a user only ever lists/reads/edits/deletes the
			// webhooks they created. The SIP engine POSTs a signed JSON payload
			// to each enabled webhook on matching call events involving the owner.
			protected.GET("/webhooks", h.Webhook.List)
			protected.POST("/webhooks", h.Webhook.Create)
			protected.GET("/webhooks/:id", h.Webhook.Get)
			protected.PUT("/webhooks/:id", h.Webhook.Update)
			protected.DELETE("/webhooks/:id", h.Webhook.Delete)

			// Per-user AI voice agents. Self-service and strictly owner-scoped —
			// a user only ever lists/reads/edits/deletes the agents they created.
			// The Node media runtime builds a live speech→LLM→speech pipeline from
			// an agent's config when a call is routed to it (offline fallback on the
			// owner's DID, an `ai_agent` routing rule, or an IVR "AI Agent" node).
			protected.GET("/ai-agents", h.AiAgent.List)
			protected.POST("/ai-agents", h.AiAgent.Create)
			protected.GET("/ai-agents/:id", h.AiAgent.Get)
			protected.PUT("/ai-agents/:id", h.AiAgent.Update)
			protected.DELETE("/ai-agents/:id", h.AiAgent.Delete)

			// PSTN call forwarding
			protected.GET("/pstn-forward/:ext", selfOrAdmin, h.Settings.GetPstnForward)
			protected.POST("/pstn-forward/:ext", selfOrAdmin, h.Settings.SetPstnForward)

			// Audit log (admin-only — spans every user).
			protected.GET("/audit", admin, h.Audit.Query)
			protected.GET("/audit/:ext", selfOrAdmin, h.Audit.GetByExtension)

			// Voicemails (a user only ever sees their own mailbox).
			protected.GET("/voicemails/:ext", selfOrAdmin, h.Voicemail.List)
			protected.GET("/voicemails/:ext/:id/audio", selfOrAdmin, h.Voicemail.Audio)
			protected.POST("/voicemails/:ext/:id/read", selfOrAdmin, h.Voicemail.MarkRead)
			protected.DELETE("/voicemails/:ext/:id", selfOrAdmin, h.Voicemail.Delete)

			// Call recordings (owner-scoped: the caller only sees recordings of
			// calls they were a party to; the owner comes from the JWT).
			protected.GET("/recordings", h.Recording.List)
			protected.GET("/recordings/:id/audio", h.Recording.Audio)
			protected.DELETE("/recordings/:id", h.Recording.Delete)

			// Users — listing every user + deleting are admin-only; reading one
			// extension is limited to the owner (or an admin).
			protected.GET("/users", admin, h.User.GetAll)
			protected.GET("/users/:ext", selfOrAdmin, h.User.GetByExtension)
			protected.DELETE("/users/:ext", admin, h.User.Delete)

			// Per-user rate overrides (billing). A user reads their own overrides;
			// create/update/delete are admin-only (pricing stays admin-controlled).
			// The Node rating engine consults these before the user's assigned plan.
			protected.GET("/users/:ext/rate-overrides", selfOrAdmin, h.Rate.ListOverrides)
			protected.POST("/users/:ext/rate-overrides", admin, h.Rate.CreateOverride)
			protected.PUT("/users/:ext/rate-overrides/:overrideId", admin, h.Rate.UpdateOverride)
			protected.DELETE("/users/:ext/rate-overrides/:overrideId", admin, h.Rate.DeleteOverride)

			// Settings (own only, or admin).
			protected.GET("/settings/:ext", selfOrAdmin, h.Settings.Get)
			protected.PUT("/settings/:ext", selfOrAdmin, h.Settings.Update)

			// Outbound caller ID (BYON). Extension is taken from the JWT inside
			// the handler, so these are unparameterised — a user only ever manages
			// their own caller ID.
			protected.GET("/caller-id", h.CallerID.Get)
			protected.POST("/caller-id/verify/start", h.CallerID.Start)
			protected.POST("/caller-id/verify/confirm", h.CallerID.Confirm)
			protected.DELETE("/caller-id", h.CallerID.Delete)

			// System-wide customization (branding + default policies). Read is
			// public (above, for the login screen); writing is admin-only.
			protected.PUT("/system-settings", admin, h.SystemSettings.Update)

			// Call rate plans + per-destination rates (billing). Pricing config is
			// admin-only; a user reads their own effective plan elsewhere.
			protected.GET("/rate-plans", admin, h.Rate.ListPlans)
			protected.POST("/rate-plans", admin, h.Rate.CreatePlan)
			protected.GET("/rate-plans/:id", admin, h.Rate.GetPlan)
			protected.PUT("/rate-plans/:id", admin, h.Rate.UpdatePlan)
			protected.DELETE("/rate-plans/:id", admin, h.Rate.DeletePlan)
			protected.GET("/rate-plans/:id/rates", admin, h.Rate.ListRates)
			protected.POST("/rate-plans/:id/rates", admin, h.Rate.CreateRate)
			protected.POST("/rate-plans/:id/rates/import", admin, h.Rate.ImportRates)
			protected.PUT("/rate-plans/:id/rates/:rateId", admin, h.Rate.UpdateRate)
			protected.DELETE("/rate-plans/:id/rates/:rateId", admin, h.Rate.DeleteRate)

			// Prepaid wallet. Self-reads (no :ext) derive the extension from the
			// JWT; the :ext variants and top-up are admin-only (ADMIN_EXTENSIONS).
			protected.GET("/balance", h.Balance.GetSelf)
			protected.GET("/balance/txns", h.Balance.TxnsSelf)
			protected.GET("/balance/:ext", h.Balance.GetByExt)
			protected.GET("/balance/:ext/txns", h.Balance.TxnsByExt)
			protected.POST("/balance/:ext/topup", h.Balance.TopUp)

			// Upstream SIP trunks (PSTN gateways). Admin-only — trunks carry
			// provider credentials and decide how external calls egress. The
			// :id/test route fires a SIP OPTIONS ping for a reachability check.
			protected.GET("/trunks", h.Trunk.List)
			protected.POST("/trunks", h.Trunk.Create)
			protected.GET("/trunks/:id", h.Trunk.Get)
			protected.PUT("/trunks/:id", h.Trunk.Update)
			protected.DELETE("/trunks/:id", h.Trunk.Delete)
			protected.POST("/trunks/:id/test", h.Trunk.Test)

			// Developer API keys for the embeddable click-to-call widget. Owner-
			// scoped (the owning extension comes from the JWT inside the handler),
			// so a user only ever manages their own keys.
			protected.GET("/api-keys", h.APIKey.List)
			protected.POST("/api-keys", h.APIKey.Create)
			protected.PUT("/api-keys/:id", h.APIKey.Update)
			protected.DELETE("/api-keys/:id", h.APIKey.Delete)

			// Edge appliance provisioning (admin). Mint a device + its one-time
			// token, assign extensions + a local trunk; the box authenticates
			// with that token to the /api/g/edge/* sync surface below.
			protected.GET("/edge-devices", admin, h.Edge.ListDevices)
			protected.POST("/edge-devices", admin, h.Edge.CreateDevice)
			protected.GET("/edge-devices/:id", admin, h.Edge.GetDevice)
			protected.PUT("/edge-devices/:id", admin, h.Edge.UpdateDevice)
			protected.DELETE("/edge-devices/:id", admin, h.Edge.DeleteDevice)

			// Calls — role-adaptive: an admin gets the full firehose + global
			// stats, a regular user gets only their own history/metrics (derived
			// from the JWT inside the handler). Reading/clearing a specific
			// extension still requires self (or admin).
			protected.GET("/calls", h.Call.GetAll)
			protected.GET("/calls/:ext", selfOrAdmin, h.Call.GetByExtension)
			// Live-call transcripts (written by the Node media runtime). Readable by
			// the call's participants or an admin; enforced in the service.
			protected.GET("/transcripts/:callId", h.Transcript.ForCall)
			protected.DELETE("/calls/:ext", selfOrAdmin, h.Call.DeleteByExtension)

			// Dashboard stats — admin sees aggregate metrics across all users; a
			// user sees stats scoped to their own call history.
			protected.GET("/stats", h.Call.Stats)

			// Block list (own only, or admin)
			protected.GET("/block/:ext", selfOrAdmin, h.Block.Get)
			protected.POST("/block/:ext", selfOrAdmin, h.Block.Add)
			protected.DELETE("/block/:ext/:number", selfOrAdmin, h.Block.Remove)

			// Forwarding (own only, or admin)
			protected.GET("/forwarding/:ext", selfOrAdmin, h.Forwarding.Get)
			protected.GET("/follow-me/:ext", selfOrAdmin, h.FollowMe.Get)
			protected.PUT("/follow-me/:ext", selfOrAdmin, h.FollowMe.Set)
			protected.POST("/forwarding/:ext", selfOrAdmin, h.Forwarding.Set)

			// Routing schedules: global business hours (admin write) and per-user
			// availability windows. A user reads and writes only their own
			// availability (selfOrAdmin); the global policy read stays open and its
			// write is admin-only.
			protected.GET("/business-hours", h.Schedule.GetBusinessHours)
			protected.PUT("/business-hours", h.Schedule.SaveBusinessHours)
			protected.GET("/availability/:ext", selfOrAdmin, h.Schedule.ListAvailability)
			protected.PUT("/availability/:ext", selfOrAdmin, h.Schedule.SaveAvailability)

			// Routing announcement wording. Read is open (engine/UI resolve
			// effective text); write is admin-only. Empty/missing key = engine
			// default, so an empty table preserves the shipped wording.
			protected.GET("/routing-prompts", h.Schedule.GetPrompts)
			protected.PUT("/routing-prompts", h.Schedule.SavePrompts)

			// Text-to-speech choices for IVR prompts. Previews are throttled
			// per extension: cloud providers bill for them.
			protected.GET("/tts/providers", h.Tts.Providers)
			protected.GET("/tts/voices", h.Tts.Voices)
			protected.POST("/tts/preview", h.Tts.PreviewLimit, h.Tts.Preview)

			// Sounds (upload). A user reads only their own uploaded sounds.
			protected.POST("/sounds/upload", h.Sound.Upload)
			protected.GET("/sounds/:ext", selfOrAdmin, h.Sound.GetByExtension)
			protected.DELETE("/sounds/:id", h.Sound.Delete)

			// System sounds — built-in FS sound library (global, not per-extension)
			protected.GET("/system-sounds", h.Sound.ListSystemSounds)
		}

		// Edge appliances — per-device-token authenticated sync surface (NOT
		// JWT). On-prem branch PBX boxes pull their extensions + trunk and push
		// CDR / voicemail. The device id comes from the X-Device-Id header (+
		// token), so these are static siblings of /edge/health (no path param).
		edge := api.Group("/edge")
		edge.Use(h.Edge.DeviceAuth())
		{
			edge.GET("/health", h.Edge.Health)
			edge.GET("/extensions", h.Edge.Extensions)
			edge.GET("/trunk", h.Edge.Trunk)
			edge.POST("/cdr", h.Edge.IngestCDR)
			edge.POST("/voicemail", h.Edge.UploadVoicemail)
		}
	}

	// Service-to-service routes for the Node engine. Kept outside /api/g so the
	// public reverse proxy never exposes them.
	internal := r.Group("/internal")
	internal.Use(middleware.RequireInternalKey(internalKey))
	{
		internal.POST("/tts/render", h.Tts.Render)
	}

	// Serve uploaded sounds as static files with aggressive caching
	// Filenames include timestamps so they're effectively immutable
	r.Use(func(c *gin.Context) {
		if len(c.Request.URL.Path) > 8 && c.Request.URL.Path[:8] == "/sounds/" {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		}
		c.Next()
	})
	r.Static("/sounds", "./uploads/sounds")

	// System sounds preview — serve the FS sound library WAVs (immutable, cached 1 year)
	sysDir := os.Getenv("FS_SYSTEM_SOUNDS_DIR")
	if sysDir == "" {
		sysDir = "../docker/freeswitch_sounds/en/us/callie"
	}
	r.Use(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/system-sounds/") {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		}
		c.Next()
	})
	r.Static("/system-sounds", sysDir)

	// IVR uploaded prompts — serve per-user uploaded IVR WAVs so the builder can
	// preview them in the browser (FreeSWITCH plays the real file from the shared
	// volume; this HTTP route is browser-only).
	ivrDir := os.Getenv("IVR_SOUND_DIR")
	if ivrDir == "" {
		ivrDir = "../docker/freeswitch_sounds/ivr"
	}
	r.Static("/ivr-sounds", ivrDir)
}
