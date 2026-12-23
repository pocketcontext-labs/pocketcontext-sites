package sitesruntime

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	analyticsBufferCap       = 2000
	analyticsFlushThreshold  = 500
	analyticsFlushInterval   = 15 * time.Second
	analyticsLiveWindow      = 5 * time.Minute
	analyticsLiveMapCap      = 10000
	analyticsScriptVersion   = "1"
)

// First-party lightweight analytics script served at GET /_s/m.js (< 2 KB, zero cookies, SPA-ready).
const analyticsScriptJS = `(function(){
if(window.__pcsites_init)return;window.__pcsites_init=1;
var ep="/_s/e",lastPath="",pvAt=0,sentDur=false;
function refHost(){
  try{if(!document.referrer)return"direct";var u=new URL(document.referrer);return u.host===location.host?"direct":u.host.replace(/^www\./,"");}catch(_){return"direct";}
}
function utms(){
  var p=new URLSearchParams(location.search);
  return{s:p.get("utm_source")||"",m:p.get("utm_medium")||"",c:p.get("utm_campaign")||""};
}
function send(payload){
  try{
    var body=JSON.stringify(payload);
    if(navigator.sendBeacon&&navigator.sendBeacon(ep,new Blob([body],{type:"application/json"})))return;
    fetch(ep,{method:"POST",headers:{"Content-Type":"application/json"},body:body,keepalive:true,credentials:"omit"}).catch(function(){});
  }catch(_){}
}
function pageview(){
  var path=location.pathname||"/";
  if(path===lastPath)return;
  lastPath=path;pvAt=Date.now();sentDur=false;
  var u=utms();
  send({t:"pageview",p:path,r:refHost(),us:u.s,um:u.m,uc:u.c});
}
function sendDuration(){
  if(sentDur||!pvAt||!lastPath)return;
  var dur=Date.now()-pvAt;
  // Never wake a sleeping VM after 4 minutes of idle tab time.
  if(dur<500||dur>240000)return;
  sentDur=true;
  send({t:"duration",p:lastPath,d:dur});
}
document.addEventListener("visibilitychange",function(){if(document.visibilityState==="hidden")sendDuration();});
var origPush=history.pushState;
if(origPush){
  history.pushState=function(){var r=origPush.apply(this,arguments);setTimeout(pageview,0);return r;};
}
window.addEventListener("popstate",function(){setTimeout(pageview,0);});
window.pcsites={
  track:function(name,props){
    if(!name||typeof name!=="string")return;
    send({t:"event",n:name.slice(0,64),p:location.pathname||"/",pr:props&&typeof props==="object"?props:undefined});
  }
};
pageview();
})();
`

type bufferedAnalyticsEvent struct {
	TS           int64
	EventType    string
	EventName    string
	Path         string
	VisitorHash  string
	SessionHash  string
	IsNewSession bool
	DurationMs   int
	ReferrerHost string
	UTMSource    string
	UTMMedium    string
	UTMCampaign  string
	Country      string
	DeviceType   string
	OS           string
	Browser      string
	PropsJSON    string
}

type liveVisitorEntry struct {
	LastSeen time.Time
	Path     string
	Country  string
}

type AnalyticsEngine struct {
	app        core.App
	mu         sync.Mutex
	buf        []bufferedAnalyticsEvent
	live       map[string]liveVisitorEntry
	sessions   map[string]int64 // visitor_hash -> last event unix ts (for 30m session detection)
	saltDay    string
	saltBytes  []byte
	flushCh    chan struct{}
	stopCh     chan struct{}
	stoppedCh  chan struct{}
	closeOnce  sync.Once
}

const analyticsEngineStoreKey = "sites.analytics.engine"

func NewAnalyticsEngine(app core.App) *AnalyticsEngine {
	eng := &AnalyticsEngine{
		app:       app,
		buf:       make([]bufferedAnalyticsEvent, 0, 128),
		live:      make(map[string]liveVisitorEntry),
		sessions:  make(map[string]int64),
		flushCh:   make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		stoppedCh: make(chan struct{}),
	}
	eng.warmLiveVisitors()
	go eng.loop()
	return eng
}

func getAnalyticsEngine(app core.App) *AnalyticsEngine {
	eng, _ := app.Store().Get(analyticsEngineStoreKey).(*AnalyticsEngine)
	return eng
}

func (a *AnalyticsEngine) warmLiveVisitors() {
	cutoff := time.Now().UTC().Add(-analyticsLiveWindow).Unix()
	recs, err := a.app.FindRecordsByFilter("analytics_events", "ts >= {:c}", "-ts", 500, 0, dbx.Params{"c": cutoff})
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range recs {
		vh := r.GetString("visitor_hash")
		if vh == "" {
			continue
		}
		ts := time.Unix(int64(r.GetInt("ts")), 0).UTC()
		if cur, ok := a.live[vh]; !ok || ts.After(cur.LastSeen) {
			a.live[vh] = liveVisitorEntry{
				LastSeen: ts,
				Path:     r.GetString("path"),
				Country:  r.GetString("country"),
			}
		}
	}
}

func (a *AnalyticsEngine) loop() {
	defer close(a.stoppedCh)
	flushTick := time.NewTicker(analyticsFlushInterval)
	defer flushTick.Stop()
	rollupTick := time.NewTicker(30 * time.Minute)
	defer rollupTick.Stop()

	for {
		select {
		case <-flushTick.C:
			_ = a.FlushNow(context.Background())
		case <-a.flushCh:
			_ = a.FlushNow(context.Background())
		case <-rollupTick.C:
			_ = a.FlushNow(context.Background())
			a.RunMaintenance()
		case <-a.stopCh:
			_ = a.FlushNow(context.Background())
			return
		}
	}
}

func (a *AnalyticsEngine) Stop() {
	a.closeOnce.Do(func() {
		close(a.stopCh)
		<-a.stoppedCh
	})
}

// FlushNow synchronously commits all buffered analytics events in a single SQLite transaction.
// Called periodically, before Drop suspend/terminate hooks, and on graceful shutdown.
func (a *AnalyticsEngine) FlushNow(ctx context.Context) error {
	a.mu.Lock()
	if len(a.buf) == 0 {
		a.mu.Unlock()
		return nil
	}
	batch := a.buf
	a.buf = make([]bufferedAnalyticsEvent, 0, 128)
	a.mu.Unlock()

	col, err := a.app.FindCachedCollectionByNameOrId("analytics_events")
	if err != nil {
		return err
	}
	return a.app.RunInTransaction(func(tx core.App) error {
		for _, ev := range batch {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rec := core.NewRecord(col)
			rec.Set("ts", ev.TS)
			rec.Set("event_type", ev.EventType)
			rec.Set("event_name", ev.EventName)
			rec.Set("path", ev.Path)
			rec.Set("visitor_hash", ev.VisitorHash)
			rec.Set("session_hash", ev.SessionHash)
			rec.Set("is_new_session", ev.IsNewSession)
			rec.Set("duration_ms", ev.DurationMs)
			rec.Set("referrer_host", ev.ReferrerHost)
			rec.Set("utm_source", ev.UTMSource)
			rec.Set("utm_medium", ev.UTMMedium)
			rec.Set("utm_campaign", ev.UTMCampaign)
			rec.Set("country", ev.Country)
			rec.Set("device_type", ev.DeviceType)
			rec.Set("os", ev.OS)
			rec.Set("browser", ev.Browser)
			rec.Set("props_json", ev.PropsJSON)
			if err := tx.Save(rec); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *AnalyticsEngine) dailySalt(now time.Time) []byte {
	day := now.UTC().Format("2006-01-02")
	a.mu.Lock()
	if a.saltDay == day && len(a.saltBytes) > 0 {
		out := append([]byte(nil), a.saltBytes...)
		a.mu.Unlock()
		return out
	}
	a.mu.Unlock()

	rec, err := a.app.FindFirstRecordByData("analytics_salts", "utc_day", day)
	var salt []byte
	if err == nil {
		if decoded, decErr := hex.DecodeString(rec.GetString("salt_hex")); decErr == nil && len(decoded) >= 16 {
			salt = decoded
		}
	}
	if len(salt) == 0 {
		salt = make([]byte, 32)
		_, _ = rand.Read(salt)
		if col, colErr := a.app.FindCachedCollectionByNameOrId("analytics_salts"); colErr == nil {
			nrec := core.NewRecord(col)
			nrec.Set("utc_day", day)
			nrec.Set("salt_hex", hex.EncodeToString(salt))
			_ = a.app.Save(nrec)
		}
		// Prune salts older than 2 days.
		cutoff := now.UTC().AddDate(0, 0, -2).Format("2006-01-02")
		if old, err := a.app.FindRecordsByFilter("analytics_salts", "utc_day < {:c}", "", 50, 0, dbx.Params{"c": cutoff}); err == nil {
			for _, o := range old {
				_ = a.app.Delete(o)
			}
		}
	}
	a.mu.Lock()
	a.saltDay = day
	a.saltBytes = salt
	a.mu.Unlock()
	return salt
}

func (a *AnalyticsEngine) hashVisitor(r *http.Request, now time.Time) (visitorHash, ipHash string) {
	salt := a.dailySalt(now)
	ip := extractClientIP(r)
	ua := r.UserAgent()
	host := strings.ToLower(strings.TrimSpace(r.Host))

	m1 := hmac.New(sha256.New, salt)
	m1.Write([]byte(ip + "|" + ua + "|" + host))
	visitorHash = hex.EncodeToString(m1.Sum(nil))[:16]

	m2 := hmac.New(sha256.New, salt)
	m2.Write([]byte("ip|" + ip))
	ipHash = hex.EncodeToString(m2.Sum(nil))[:16]
	return visitorHash, ipHash
}

func (a *AnalyticsEngine) RecordFromRequest(r *http.Request, evType, evName, rawPath, refHost, utmS, utmM, utmC string, durationMs int, props map[string]any) {
	settings := getSettings(a.app)
	if !settings.AnalyticsEnabled {
		return
	}
	ua := r.UserAgent()
	if isBotUserAgent(ua) {
		return
	}
	now := time.Now().UTC()
	ts := now.Unix()
	vh, _ := a.hashVisitor(r, now)
	pathClean := normalizeAnalyticsPath(rawPath)
	country := extractCountry(r)
	device, osName, browser := parseUserAgent(ua)
	ref := normalizeReferrerHost(refHost)

	var propsJSON string
	if len(props) > 0 {
		if b, err := json.Marshal(props); err == nil {
			if len(b) > 1024 {
				b = b[:1024]
			}
			propsJSON = string(b)
		}
	}

	a.mu.Lock()
	// 30-minute session window.
	lastTS, seen := a.sessions[vh]
	isNewSession := !seen || (ts-lastTS) > 1800
	if len(a.sessions) > analyticsLiveMapCap {
		a.sessions = make(map[string]int64)
	}
	a.sessions[vh] = ts
	sessionBucket := ts / 1800
	sm := sha256.Sum256([]byte(vh + ":" + string(rune(sessionBucket%10000))))
	sh := hex.EncodeToString(sm[:])[:16]

	if len(a.live) >= analyticsLiveMapCap {
		cutoff := now.Add(-analyticsLiveWindow)
		for k, v := range a.live {
			if v.LastSeen.Before(cutoff) {
				delete(a.live, k)
			}
		}
	}
	a.live[vh] = liveVisitorEntry{LastSeen: now, Path: pathClean, Country: country}

	ev := bufferedAnalyticsEvent{
		TS:           ts,
		EventType:    evType,
		EventName:    strings.TrimSpace(evName),
		Path:         pathClean,
		VisitorHash:  vh,
		SessionHash:  sh,
		IsNewSession: isNewSession,
		DurationMs:   durationMs,
		ReferrerHost: ref,
		UTMSource:    truncateStr(utmS, 64),
		UTMMedium:    truncateStr(utmM, 64),
		UTMCampaign:  truncateStr(utmC, 64),
		Country:      country,
		DeviceType:   device,
		OS:           osName,
		Browser:      browser,
		PropsJSON:    propsJSON,
	}

	if len(a.buf) >= analyticsBufferCap {
		// Drop oldest when strictly capped to protect 1x RAM budget.
		copy(a.buf, a.buf[1:])
		a.buf[len(a.buf)-1] = ev
	} else {
		a.buf = append(a.buf, ev)
	}
	shouldFlush := len(a.buf) >= analyticsFlushThreshold
	a.mu.Unlock()

	if shouldFlush {
		select {
		case a.flushCh <- struct{}{}:
		default:
		}
	}
}

func (a *AnalyticsEngine) LiveSnapshot() (int, []map[string]any) {
	cutoff := time.Now().UTC().Add(-analyticsLiveWindow)
	a.mu.Lock()
	defer a.mu.Unlock()
	pathCounts := map[string]int{}
	active := 0
	for k, v := range a.live {
		if v.LastSeen.Before(cutoff) {
			delete(a.live, k)
			continue
		}
		active++
		pathCounts[v.Path]++
	}
	type pair struct {
		path  string
		count int
	}
	pairs := make([]pair, 0, len(pathCounts))
	for p, c := range pathCounts {
		pairs = append(pairs, pair{p, c})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].count != pairs[j].count {
			return pairs[i].count > pairs[j].count
		}
		return pairs[i].path < pairs[j].path
	})
	top := make([]map[string]any, 0, min(len(pairs), 10))
	for i := 0; i < len(pairs) && i < 10; i++ {
		top = append(top, map[string]any{"path": pairs[i].path, "visitors": pairs[i].count})
	}
	return active, top
}

// RunMaintenance rolls completed UTC days into analytics_daily_pages/analytics_daily_dims
// and prunes raw events older than retention_days or exceeding MaxRawAnalyticsRows.
func (a *AnalyticsEngine) RunMaintenance() {
	settings := getSettings(a.app)
	retDays := settings.AnalyticsRetentionDays
	if retDays <= 0 {
		retDays = DefaultRetentionDays
	}
	cutoffTS := time.Now().UTC().AddDate(0, 0, -retDays).Unix()
	todayStart := time.Now().UTC().Truncate(24 * time.Hour).Unix()

	// Roll up yesterday and any earlier unrolled days before pruning.
	recs, err := a.app.FindRecordsByFilter("analytics_events", "ts < {:t}", "ts", 5000, 0, dbx.Params{"t": todayStart})
	if err == nil && len(recs) > 0 {
		type pageAgg struct {
			pvs       int
			visitors  map[string]bool
			entries   int
			durMs     int
		}
		type dimAgg struct {
			hits     int
			visitors map[string]bool
		}
		dayPages := map[string]map[string]*pageAgg{}
		dayDims := map[string]map[string]*dimAgg{}
		for _, r := range recs {
			day := time.Unix(int64(r.GetInt("ts")), 0).UTC().Format("2006-01-02")
			evType := r.GetString("event_type")
			vh := r.GetString("visitor_hash")
			p := r.GetString("path")
			if evType == "pageview" {
				if dayPages[day] == nil {
					dayPages[day] = map[string]*pageAgg{}
				}
				pa := dayPages[day][p]
				if pa == nil {
					pa = &pageAgg{visitors: map[string]bool{}}
					dayPages[day][p] = pa
				}
				pa.pvs++
				if vh != "" {
					pa.visitors[vh] = true
				}
				if r.GetBool("is_new_session") {
					pa.entries++
				}
			}
			addDim := func(dt, dv string) {
				if dv == "" {
					return
				}
				if dayDims[day] == nil {
					dayDims[day] = map[string]*dimAgg{}
				}
				key := dt + "\x00" + dv
				da := dayDims[day][key]
				if da == nil {
					da = &dimAgg{visitors: map[string]bool{}}
					dayDims[day][key] = da
				}
				da.hits++
				if vh != "" {
					da.visitors[vh] = true
				}
			}
			if evType == "pageview" {
				addDim("country", r.GetString("country"))
				addDim("referrer", r.GetString("referrer_host"))
				addDim("device", r.GetString("device_type"))
				addDim("os", r.GetString("os"))
				addDim("browser", r.GetString("browser"))
				if us := r.GetString("utm_source"); us != "" {
					addDim("utm_source", us)
				}
			} else if evType == "event" || evType == "form_submit" {
				addDim("event", r.GetString("event_name"))
			}
		}
		var toSave []*core.Record
		if pCol, err := a.app.FindCachedCollectionByNameOrId("analytics_daily_pages"); err == nil {
			for day, pages := range dayPages {
				for p, pa := range pages {
					uniqueVisitors := len(pa.visitors)
					rec, findErr := a.app.FindFirstRecordByFilter("analytics_daily_pages", "day = {:d} && path = {:p}", dbx.Params{"d": day, "p": p})
					if findErr == nil {
						if rec.GetInt("pageviews") == pa.pvs &&
							rec.GetInt("unique_visitors") == uniqueVisitors &&
							rec.GetInt("entries") == pa.entries &&
							rec.GetInt("total_duration_ms") == pa.durMs {
							continue
						}
					} else {
						rec = core.NewRecord(pCol)
						rec.Set("day", day)
						rec.Set("path", p)
					}
					rec.Set("pageviews", pa.pvs)
					rec.Set("unique_visitors", uniqueVisitors)
					rec.Set("entries", pa.entries)
					rec.Set("total_duration_ms", pa.durMs)
					toSave = append(toSave, rec)
				}
			}
		}
		if dCol, err := a.app.FindCachedCollectionByNameOrId("analytics_daily_dims"); err == nil {
			for day, dims := range dayDims {
				for key, da := range dims {
					dt, dv, _ := strings.Cut(key, "\x00")
					uniqueVisitors := len(da.visitors)
					rec, findErr := a.app.FindFirstRecordByFilter("analytics_daily_dims", "day = {:d} && dim_type = {:t} && dim_value = {:v}", dbx.Params{"d": day, "t": dt, "v": dv})
					if findErr == nil {
						if rec.GetInt("hits") == da.hits &&
							rec.GetInt("unique_visitors") == uniqueVisitors {
							continue
						}
					} else {
						rec = core.NewRecord(dCol)
						rec.Set("day", day)
						rec.Set("dim_type", dt)
						rec.Set("dim_value", dv)
					}
					rec.Set("hits", da.hits)
					rec.Set("unique_visitors", uniqueVisitors)
					toSave = append(toSave, rec)
				}
			}
		}
		if len(toSave) > 0 {
			_ = a.app.RunInTransaction(func(tx core.App) error {
				for _, rec := range toSave {
					if err := tx.Save(rec); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}

	// Prune raw events older than retention_days only when expired rows exist.
	var expired int
	if err := a.app.DB().NewQuery("SELECT count(*) FROM analytics_events WHERE ts < {:c}").Bind(dbx.Params{"c": cutoffTS}).Row(&expired); err == nil && expired > 0 {
		_, _ = a.app.DB().NewQuery("DELETE FROM analytics_events WHERE ts < {:c}").Bind(dbx.Params{"c": cutoffTS}).Execute()
	}

	// Hard row cap guardrail for 2 GiB Drop volume.
	var total int
	if err := a.app.DB().NewQuery("SELECT count(*) FROM analytics_events").Row(&total); err == nil && total > MaxRawAnalyticsRows {
		excess := total - MaxRawAnalyticsRows
		_, _ = a.app.DB().NewQuery("DELETE FROM analytics_events WHERE id IN (SELECT id FROM analytics_events ORDER BY ts ASC LIMIT {:n})").Bind(dbx.Params{"n": excess}).Execute()
	}
}

// Summary builds the Rybbit-style analytics response for Studio UI and MCP sites_read(op:"analytics.summary").
func (a *AnalyticsEngine) Summary(period, filterPath, filterCountry, filterReferrer string) map[string]any {
	// Include buffered in-RAM events immediately so live demos never wait 15s for flush!
	now := time.Now().UTC()
	var sinceTS int64
	bucketSec := int64(3600) // hourly default
	switch strings.ToLower(strings.TrimSpace(period)) {
	case "live":
		sinceTS = now.Add(-30 * time.Minute).Unix()
		bucketSec = 60
	case "today":
		sinceTS = now.Truncate(24 * time.Hour).Unix()
		bucketSec = 3600
	case "24h", "":
		period = "24h"
		sinceTS = now.Add(-24 * time.Hour).Unix()
		bucketSec = 3600
	case "7d":
		sinceTS = now.AddDate(0, 0, -7).Unix()
		bucketSec = 86400
	case "30d":
		sinceTS = now.AddDate(0, 0, -30).Unix()
		bucketSec = 86400
	case "all":
		sinceTS = 0
		bucketSec = 86400
	default:
		period = "24h"
		sinceTS = now.Add(-24 * time.Hour).Unix()
		bucketSec = 3600
	}

	// Collect events from SQLite + in-RAM unflushed buffer.
	events := make([]bufferedAnalyticsEvent, 0, 256)
	filter := "ts >= {:s}"
	params := dbx.Params{"s": sinceTS}
	if recs, err := a.app.FindRecordsByFilter("analytics_events", filter, "ts", 20000, 0, params); err == nil {
		for _, r := range recs {
			events = append(events, bufferedAnalyticsEvent{
				TS:           int64(r.GetInt("ts")),
				EventType:    r.GetString("event_type"),
				EventName:    r.GetString("event_name"),
				Path:         r.GetString("path"),
				VisitorHash:  r.GetString("visitor_hash"),
				SessionHash:  r.GetString("session_hash"),
				IsNewSession: r.GetBool("is_new_session"),
				DurationMs:   r.GetInt("duration_ms"),
				ReferrerHost: r.GetString("referrer_host"),
				UTMSource:    r.GetString("utm_source"),
				UTMMedium:    r.GetString("utm_medium"),
				UTMCampaign:  r.GetString("utm_campaign"),
				Country:      r.GetString("country"),
				DeviceType:   r.GetString("device_type"),
				OS:           r.GetString("os"),
				Browser:      r.GetString("browser"),
			})
		}
	}
	a.mu.Lock()
	for _, ev := range a.buf {
		if ev.TS >= sinceTS {
			events = append(events, ev)
		}
	}
	a.mu.Unlock()

	uniqueVisitors := map[string]bool{}
	sessionPVs := map[string]int{}
	var pageviews, formSubmits, totalDurMs, durCount int

	type bucketStats struct {
		pvs      int
		visitors map[string]bool
	}
	buckets := map[int64]*bucketStats{}

	pages := map[string]int{}
	pageVisitors := map[string]map[string]bool{}
	referrers := map[string]int{}
	countries := map[string]int{}
	devices := map[string]int{}
	oses := map[string]int{}
	browsers := map[string]int{}
	utmSources := map[string]int{}
	customEvents := map[string]int{}

	for _, ev := range events {
		if filterPath != "" && ev.Path != filterPath {
			continue
		}
		if filterCountry != "" && !strings.EqualFold(ev.Country, filterCountry) {
			continue
		}
		if filterReferrer != "" && !strings.EqualFold(ev.ReferrerHost, filterReferrer) {
			continue
		}
		switch ev.EventType {
		case "pageview":
			pageviews++
			if ev.VisitorHash != "" {
				uniqueVisitors[ev.VisitorHash] = true
			}
			if ev.SessionHash != "" {
				sessionPVs[ev.SessionHash]++
			}
			bKey := (ev.TS / bucketSec) * bucketSec
			bs := buckets[bKey]
			if bs == nil {
				bs = &bucketStats{visitors: map[string]bool{}}
				buckets[bKey] = bs
			}
			bs.pvs++
			if ev.VisitorHash != "" {
				bs.visitors[ev.VisitorHash] = true
			}
			pages[ev.Path]++
			if pageVisitors[ev.Path] == nil {
				pageVisitors[ev.Path] = map[string]bool{}
			}
			if ev.VisitorHash != "" {
				pageVisitors[ev.Path][ev.VisitorHash] = true
			}
			referrers[ev.ReferrerHost]++
			countries[ev.Country]++
			devices[ev.DeviceType]++
			oses[ev.OS]++
			browsers[ev.Browser]++
			if ev.UTMSource != "" {
				utmSources[ev.UTMSource]++
			}
		case "duration":
			if ev.DurationMs > 0 && ev.DurationMs <= 240000 {
				totalDurMs += ev.DurationMs
				durCount++
			}
		case "form_submit":
			formSubmits++
			if ev.EventName != "" {
				customEvents[ev.EventName]++
			}
		case "event":
			if ev.EventName != "" {
				customEvents[ev.EventName]++
			}
		}
	}

	bounces := 0
	for _, count := range sessionPVs {
		if count == 1 {
			bounces++
		}
	}
	bounceRate := 0.0
	if len(sessionPVs) > 0 {
		bounceRate = float64(bounces) * 100.0 / float64(len(sessionPVs))
	}
	avgDurSec := 0
	if durCount > 0 {
		avgDurSec = (totalDurMs / durCount) / 1000
	}

	// Build contiguous timeseries for charting.
	series := make([]map[string]any, 0, 32)
	if sinceTS > 0 {
		startB := (sinceTS / bucketSec) * bucketSec
		endB := (now.Unix() / bucketSec) * bucketSec
		for t := startB; t <= endB; t += bucketSec {
			bs := buckets[t]
			pvs, vis := 0, 0
			if bs != nil {
				pvs = bs.pvs
				vis = len(bs.visitors)
			}
			label := time.Unix(t, 0).UTC().Format("Jan 02")
			if bucketSec == 3600 {
				label = time.Unix(t, 0).UTC().Format("15:04")
			} else if bucketSec == 60 {
				label = time.Unix(t, 0).UTC().Format("15:04")
			}
			series = append(series, map[string]any{
				"ts":        t,
				"label":     label,
				"pageviews": pvs,
				"visitors":  vis,
			})
		}
	} else {
		keys := make([]int64, 0, len(buckets))
		for k := range buckets {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for _, t := range keys {
			bs := buckets[t]
			series = append(series, map[string]any{
				"ts":        t,
				"label":     time.Unix(t, 0).UTC().Format("Jan 02"),
				"pageviews": bs.pvs,
				"visitors":  len(bs.visitors),
			})
		}
	}

	topPages := make([]map[string]any, 0, len(pages))
	for p, count := range pages {
		topPages = append(topPages, map[string]any{
			"path":      p,
			"pageviews": count,
			"visitors":  len(pageVisitors[p]),
		})
	}
	sort.Slice(topPages, func(i, j int) bool {
		ci, cj := topPages[i]["pageviews"].(int), topPages[j]["pageviews"].(int)
		if ci != cj {
			return ci > cj
		}
		return topPages[i]["path"].(string) < topPages[j]["path"].(string)
	})
	if len(topPages) > 20 {
		topPages = topPages[:20]
	}

	rankMap := func(m map[string]int, limit int) []map[string]any {
		type kv struct {
			k string
			v int
		}
		items := make([]kv, 0, len(m))
		for k, v := range m {
			if k == "" {
				k = "Unknown"
			}
			items = append(items, kv{k, v})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].v != items[j].v {
				return items[i].v > items[j].v
			}
			return items[i].k < items[j].k
		})
		if len(items) > limit {
			items = items[:limit]
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]any{"name": it.k, "count": it.v})
		}
		return out
	}

	liveCount, livePages := a.LiveSnapshot()

	return map[string]any{
		"period":            period,
		"live_visitors":     liveCount,
		"live_pages":        livePages,
		"visitors":          len(uniqueVisitors),
		"pageviews":         pageviews,
		"sessions":          len(sessionPVs),
		"bounce_rate":       int(bounceRate + 0.5),
		"avg_duration_sec":  avgDurSec,
		"form_submissions":  formSubmits,
		"timeseries":        series,
		"top_pages":         topPages,
		"referrers":         rankMap(referrers, 15),
		"countries":         rankMap(countries, 15),
		"devices":           rankMap(devices, 10),
		"os":                rankMap(oses, 10),
		"browsers":          rankMap(browsers, 10),
		"utm_sources":       rankMap(utmSources, 10),
		"custom_events":     rankMap(customEvents, 15),
	}
}

func extractClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func extractCountry(r *http.Request) string {
	c := strings.ToUpper(strings.TrimSpace(r.Header.Get("CF-IPCountry")))
	if len(c) == 2 && c != "XX" && c != "T1" {
		return c
	}
	return "XX"
}

func normalizeAnalyticsPath(raw string) string {
	p := strings.TrimSpace(raw)
	if idx := strings.IndexAny(p, "?#"); idx >= 0 {
		p = p[:idx]
	}
	if p == "" || !strings.HasPrefix(p, "/") {
		return "/"
	}
	if len(p) > 256 {
		p = p[:256]
	}
	return p
}

func normalizeReferrerHost(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s == "direct" {
		return "direct"
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = strings.ToLower(u.Hostname())
		}
	}
	s = strings.TrimPrefix(s, "www.")
	if len(s) > 120 {
		s = s[:120]
	}
	if s == "" {
		return "direct"
	}
	return s
}

func truncateStr(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

func isBotUserAgent(ua string) bool {
	l := strings.ToLower(strings.TrimSpace(ua))
	if l == "" {
		return true
	}
	for _, needle := range []string{
		"bot", "crawler", "spider", "slurp", "mediapartners",
		"headlesschrome", "phantomjs", "lighthouse", "pagespeed",
		"curl/", "wget/", "python-requests", "go-http-client", "axios/",
		"facebookexternalhit", "twitterbot", "linkedinbot", "discordbot", "slackbot", "whatsapp",
		"uptimerobot", "pingdom", "datadog", "ahrefs", "semrush", "mj12bot", "bingpreview",
	} {
		if strings.Contains(l, needle) {
			return true
		}
	}
	return false
}

func parseUserAgent(ua string) (device, osName, browser string) {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "ipad") || strings.Contains(l, "tablet"):
		device = "tablet"
	case strings.Contains(l, "mobile") || strings.Contains(l, "iphone") || strings.Contains(l, "android"):
		device = "mobile"
	default:
		device = "desktop"
	}

	switch {
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad") || strings.Contains(l, "ios"):
		osName = "iOS"
	case strings.Contains(l, "android"):
		osName = "Android"
	case strings.Contains(l, "mac os x") || strings.Contains(l, "macintosh"):
		osName = "macOS"
	case strings.Contains(l, "windows"):
		osName = "Windows"
	case strings.Contains(l, "cros"):
		osName = "ChromeOS"
	case strings.Contains(l, "linux"):
		osName = "Linux"
	default:
		osName = "Other"
	}

	switch {
	case strings.Contains(l, "edg/"):
		browser = "Edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		browser = "Opera"
	case strings.Contains(l, "firefox/") || strings.Contains(l, "fxios"):
		browser = "Firefox"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios"):
		browser = "Chrome"
	case strings.Contains(l, "safari/"):
		browser = "Safari"
	default:
		browser = "Other"
	}
	return device, osName, browser
}
