package app

// Layout "chida": come vertical (L4), con CPU/GPU/DRAM/memoria come grafici storici,
// consumi a sinistra e ventole/temperature sotto i processi.
// Vive in questo file e si registra da solo, così i fix di upstream si prendono
// senza conflitti.

/*
#cgo LDFLAGS: -framework CoreFoundation -framework IOKit
#include <IOKit/IOKitLib.h>
#include <CoreFoundation/CoreFoundation.h>

// Memoria di sistema in uso dalla GPU ("In use system memory" di IOAccelerator, come ioreg).
static long long chidaGPUMemBytes(void) {
	io_iterator_t it;
	if (IOServiceGetMatchingServices(kIOMainPortDefault, IOServiceMatching("IOAccelerator"), &it) != KERN_SUCCESS) return 0;
	long long total = 0;
	io_object_t s;
	while ((s = IOIteratorNext(it))) {
		CFTypeRef st = IORegistryEntryCreateCFProperty(s, CFSTR("PerformanceStatistics"), kCFAllocatorDefault, 0);
		if (st) {
			if (CFGetTypeID(st) == CFDictionaryGetTypeID()) {
				CFTypeRef n = CFDictionaryGetValue(st, CFSTR("In use system memory"));
				long long v;
				if (n && CFGetTypeID(n) == CFNumberGetTypeID() && CFNumberGetValue(n, kCFNumberLongLongType, &v)) total += v;
			}
			CFRelease(st);
		}
		IOObjectRelease(s);
	}
	IOObjectRelease(it);
	return total;
}

#include <IOKit/IOCFPlugIn.h>
#include <IOKit/storage/nvme/NVMeSMARTLibExternal.h>

typedef struct { int warn, spare, thr, used; unsigned long long written, media; } chidaSmart;

// SMART NVMe (log 0x02) con il plugin di Apple, come smartctl. smartctl apre il plugin sul
// controller e senza root fallisce; sul nodo che dichiara "NVMe SMART Capable"
// (IOEmbeddedNVMeBlockDevice) funziona da utente normale.
// shortcut: prende il primo disco NVMe trovato (l'interno sui Mac Apple silicon); con più dischi NVMe scegliere per BSD name.
static int chidaReadSMART(chidaSmart *o) {
	CFMutableDictionaryRef m = CFDictionaryCreateMutable(kCFAllocatorDefault, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFMutableDictionaryRef p = CFDictionaryCreateMutable(kCFAllocatorDefault, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(p, CFSTR(kIOPropertyNVMeSMARTCapableKey), kCFBooleanTrue);
	CFDictionarySetValue(m, CFSTR(kIOPropertyMatchKey), p);
	CFRelease(p);
	io_service_t s = IOServiceGetMatchingService(kIOMainPortDefault, m); // consuma m
	if (!s) return -1;
	IOCFPlugInInterface **pi = NULL;
	SInt32 score;
	int ret = IOCreatePlugInInterfaceForService(s, kIONVMeSMARTUserClientTypeID, kIOCFPlugInInterfaceID, &pi, &score);
	if (ret == KERN_SUCCESS && pi) {
		ret = -2;
		IONVMeSMARTInterface **si = NULL;
		if ((*pi)->QueryInterface(pi, CFUUIDGetUUIDBytes(kIONVMeSMARTInterfaceID), (LPVOID *)&si) == S_OK && si) {
			NVMeSMARTData d;
			ret = (*si)->SMARTReadData(si, &d);
			if (ret == kIOReturnSuccess) {
				o->warn = d.CRITICAL_WARNING;
				o->spare = d.AVAILABLE_SPARE;
				o->thr = d.AVAILABLE_SPARE_THRESHOLD;
				o->used = d.PERCENTAGE_USED;
				o->written = d.DATA_UNITS_WRITTEN[0]; // parte bassa dei 128 bit: basta fino a 9 ZB
				o->media = d.MEDIA_ERRORS[0];
			}
			(*si)->Release(si);
		}
		IODestroyPlugInInterface(pi);
	}
	IOObjectRelease(s);
	return ret;
}
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ui "github.com/metaspartan/gotui/v5"
	w "github.com/metaspartan/gotui/v5/widgets"
)

const LayoutChida = "chida"

func init() {
	layoutOrder = append([]string{LayoutChida}, layoutOrder...) // primo con "l"
	namedLayoutSetters[LayoutChida] = setChidaLayoutGrid
	chidaSSDRead() // prima di upstream: vedi chidaSSDRead
}

var chidaCPU, chidaGPU, chidaBW, chidaMem *tailChart
var chidaFans, chidaTemps *textPanel

func setChidaLayoutGrid() {
	if chidaCPU == nil {
		chidaCPU = &tailChart{cpuHistoryChart, func() string { return cpuGauge.Title }, nil, nil}
		chidaGPU = &tailChart{gpuHistoryChart, func() string { return gpuGauge.Title }, nil, nil}
		chidaBW = &tailChart{memBWHistoryChart, func() string {
			return fmt.Sprintf("DRAM  R %.1f GB/s · W %.1f GB/s", lastCPUMetrics.DRAMReadBW, lastCPUMetrics.DRAMWriteBW)
		}, []string{"R", "W"}, nil}
		chidaMem = &tailChart{memoryHistoryChart, nil, []string{"Usata", "Swap", "GPU"}, addGPUMem}
		chidaFans = newTextPanel(chidaFanText)
		chidaTemps = newTextPanel(chidaTempText)
	}
	grid.Set(
		ui.NewRow(1.0,
			ui.NewCol(0.4,
				ui.NewRow(1.25/8, chidaCPU),
				ui.NewRow(1.25/8, chidaGPU),
				ui.NewRow(1.0/8, chidaBW),
				ui.NewRow(1.5/8, chidaMem),
				ui.NewRow(1.375/8, chidaNetSSD{NetworkInfo}), // ~1 riga in meno a 64 righe
				ui.NewRow(1.625/8,
					ui.NewCol(1.0/2, PowerChart),
					ui.NewCol(1.0/2, sparklineGroup),
				),
			),
			ui.NewCol(0.6,
				ui.NewRow(0.68, processList),
				ui.NewRow(0.32,
					ui.NewCol(1.0/2, chidaFans),
					ui.NewCol(1.0/2, chidaTemps),
				),
			),
		),
	)
}

// tailChart disegna solo gli ultimi punti che entrano nel riquadro: gli update di
// upstream tagliano la storia sulla larghezza dei loro layout e StepChart disegna
// da sinistra, quindi senza taglio si vedrebbe la parte vecchia.
type tailChart struct {
	*w.StepChart
	title  func() string
	series []string           // nomi delle linee, davanti alle etichette
	extra  func(*w.StepChart) // aggiunge serie nostre ai dati di upstream
}

func (t *tailChart) Draw(buf *ui.Buffer) {
	if t.extra != nil {
		t.extra(t.StepChart)
	}
	if n := t.Inner.Dx(); n > 0 {
		for i, d := range t.Data {
			if len(d) > n {
				t.Data[i] = d[len(d)-n:]
			}
		}
	}
	if t.title != nil {
		t.Title = t.title()
	}
	for i, name := range t.series {
		if i < len(t.DataLabels) && !strings.HasPrefix(t.DataLabels[i], name) {
			t.DataLabels[i] = name + " " + t.DataLabels[i]
		}
	}
	// I temi standard forzano un solo colore per tutte le linee: la seconda va distinta.
	if len(t.series) > 1 {
		second := ui.ColorYellow // come temperature e ventole in salita
		if t.BorderStyle.Fg == second {
			second = ui.ColorMagenta
		}
		t.LineColors = []ui.Color{t.BorderStyle.Fg, second, ui.NewRGBColor(255, 175, 95)} // terza: arancione chiaro
	}
	t.StepChart.Draw(buf)
}

var chidaGPUHist []float64

// addGPUMem aggiunge la memoria GPU come terza linea, senza sottrarla a nulla.
// Upstream riscrive Data con 2 serie a ogni campione: 2 serie = campione nuovo da completare.
func addGPUMem(sc *w.StepChart) {
	if len(sc.Data) != 2 {
		return
	}
	gb := float64(C.chidaGPUMemBytes()) / 1024 / 1024 / 1024
	// Stessa lunghezza della storia di upstream, con zeri a sinistra: le linee restano allineate a destra.
	n := len(memoryUsedHistory)
	h := append(chidaGPUHist, gb)
	if len(h) < n {
		h = append(make([]float64, n-len(h)), h...)
	}
	chidaGPUHist = h[len(h)-n:]
	sc.Data = append(sc.Data, chidaGPUHist)
	sc.DataLabels = append(sc.DataLabels, fmt.Sprintf("%.1fGB", gb))
	sc.Title += fmt.Sprintf(", GPU: %.1fGB", gb)
}

// textPanel rigenera titolo e testo a ogni disegno, con lo stile del pannello rete (tema).
type textPanel struct {
	*w.Paragraph
	text func(width int) (title, text string)
}

func newTextPanel(text func(int) (string, string)) *textPanel {
	return &textPanel{w.NewParagraph(), text}
}

func (p *textPanel) Draw(buf *ui.Buffer) {
	p.BorderStyle, p.TitleStyle, p.TextStyle = NetworkInfo.BorderStyle, NetworkInfo.TitleStyle, NetworkInfo.TextStyle
	p.Title, p.Text = p.text(p.Inner.Dx())
	p.Paragraph.Draw(buf)
}

func chidaThemeColor() string {
	c := currentConfig.Theme
	if c == "" {
		c = "green"
	}
	if IsLightMode && c == "white" {
		c = "black"
	}
	return c
}

// Stesso contenuto del pannello ventole di L21, con lo stato di fanboost nel titolo.
func chidaFanText(int) (string, string) {
	title := "Ventole · AUTO (curva Apple)"
	for _, f := range lastCPUMetrics.Fans {
		if f.Mode == 1 {
			title = "Ventole · BOOST (manuale)"
		}
	}
	return title, buildFanStatusText(chidaThemeColor())
}

// Riga con i massimi che usa fanboost (SSD da NVMe SMART), poi i gruppi di L21.
func chidaTempText(int) (string, string) {
	var cpu, gpu, mem, ssd, bat float64
	for _, s := range lastCPUMetrics.TempSensors {
		k, v := s.Key, s.Value
		if v <= 0 || v >= 150 {
			continue
		}
		switch {
		case strings.HasPrefix(k, "Tp"), strings.HasPrefix(k, "Te"):
			cpu = max(cpu, v)
		case strings.HasPrefix(k, "Tg"):
			gpu = max(gpu, v)
		case strings.HasPrefix(k, "Tm"):
			mem = max(mem, v)
		case strings.HasPrefix(k, "Nv"):
			ssd = max(ssd, v)
		case k == "TB0T", k == "TB1T", k == "TB2T":
			bat = max(bat, v)
		}
	}
	t := func(v float64) string {
		if v == 0 {
			return "n/d"
		}
		return formatTemp(v)
	}
	tc := chidaThemeColor()
	lines := []string{fmt.Sprintf("[fanboost max](fg:%s,mod:bold)  CPU %s  GPU %s  MEM %s  SSD %s  BAT %s", tc, t(cpu), t(gpu), t(mem), t(ssd), t(bat)), ""}
	lines = append(lines, buildGroupedTempLines(lastCPUMetrics.TempSensors, tc)...)
	return "Temperature", strings.Join(lines, "\n")
}

// chidaNetSSD è il pannello Network & Disk di upstream con due righe SSD in fondo.
// Upstream riscrive Text a ogni campione: le righe si aggiungono solo durante il disegno.
type chidaNetSSD struct{ *w.Paragraph }

func (p chidaNetSSD) Draw(buf *ui.Buffer) {
	orig := p.Text
	p.Text = orig + "\n" + chidaSSDText()
	p.Paragraph.Draw(buf)
	p.Text = orig
}

// ssdSnap è una foto del contatore SMART delle scritture (1 unità = 512000 byte).
type ssdSnap struct {
	T int64  `json:"t"` // unix
	W uint64 `json:"w"`
}

const ssdUnit = 512000

var chidaSSD struct {
	at    time.Time
	ok    bool // almeno una lettura riuscita: si mostrano gli ultimi valori buoni
	fresh bool // lettura nuova da salvare nello storico
	err   C.int
	s     C.chidaSmart
	hist  []ssdSnap
}

// chidaSSDRead legge SMART al massimo una volta al minuto (valori lenti).
// Bug di upstream: readNVMeSMARTTemps non chiude il plugin, che accetta una sola connessione,
// quindi dopo la sua prima lettura SMART resta occupato (0xe00002be) per tutti finché mactop è aperto,
// smartctl compreso. Per questo la prima lettura parte in init(), prima di upstream; se poi upstream
// viene corretto, le letture successive tornano a funzionare da sole.
func chidaSSDRead() {
	s := &chidaSSD
	s.at = time.Now()
	var d C.chidaSmart
	if s.err = C.chidaReadSMART(&d); s.err == 0 {
		s.s, s.ok, s.fresh = d, true, true
	}
}

func chidaSSDText() string {
	s := &chidaSSD
	if time.Since(s.at) >= time.Minute {
		chidaSSDRead()
	}
	if s.fresh {
		s.hist = chidaRecordSnap(s.hist, ssdSnap{s.at.Unix(), uint64(s.s.written)})
		s.fresh = false
	}
	if !s.ok {
		return fmt.Sprintf("SSD  SMART occupato da un altro processo (0x%x)", uint32(s.err))
	}
	month := "mese n/d" // storico ancora sotto un giorno
	if u, approx, ok := chidaMonthly(s.hist, ssdSnap{time.Now().Unix(), uint64(s.s.written)}); ok {
		month = "mese " + map[bool]string{true: "~"}[approx] + formatBytesDecimal(u*ssdUnit, "auto")
	}
	line1 := fmt.Sprintf("SSD  vita residua %d%% · scritti %s · %s",
		max(0, 100-int(s.s.used)), formatBytesDecimal(float64(s.s.written)*ssdUnit, "auto"), month)
	return line1 + "\n" + chidaSMARTHealth(int(s.s.warn), int(s.s.spare), int(s.s.thr), uint64(s.s.media))
}

// chidaSMARTHealth: Critical Warning, Media and Data Integrity Errors e Available Spare,
// "OK" o il problema in arancione.
func chidaSMARTHealth(warn, spare, thr int, media uint64) string {
	bad := func(s string) string { return "[" + s + "](fg:" + chidaOrange + ")" }
	cw := "avvisi OK"
	if warn != 0 {
		var why []string
		for i, n := range []string{"riserva sotto soglia", "temperatura", "affidabilità ridotta", "sola lettura", "backup memoria volatile"} {
			if warn&(1<<i) != 0 {
				why = append(why, n)
			}
		}
		if len(why) == 0 {
			why = []string{fmt.Sprintf("0x%02x", warn)}
		}
		cw = bad("avviso critico: " + strings.Join(why, ", "))
	}
	me := "errori OK"
	if media > 0 {
		me = bad(fmt.Sprintf("errori integrità: %d", media))
	}
	sp := "riserva OK"
	if spare < thr {
		sp = bad(fmt.Sprintf("riserva %d%% < soglia %d%%", spare, thr))
	}
	return "SMART  " + cw + " · " + me + " · " + sp
}

const chidaOrange = "#ffaf5f"

// chidaRecordSnap tiene al massimo una foto al giorno per 400 giorni in ssd_history.json.
// Gli errori di file si ignorano: senza storico manca solo il valore mensile.
func chidaRecordSnap(hist []ssdSnap, now ssdSnap) []ssdSnap {
	path := filepath.Join(mactopStateDir(), "ssd_history.json")
	if hist == nil {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &hist)
		}
	}
	if n := len(hist); n > 0 && now.W < hist[n-1].W {
		hist = nil // contatore calato: storico di un altro disco
	}
	if n := len(hist); n > 0 && now.T-hist[n-1].T < 86400 {
		return hist
	}
	hist = append(hist, now)
	for len(hist) > 0 && now.T-hist[0].T > 400*86400 {
		hist = hist[1:]
	}
	if b, err := json.Marshal(hist); err == nil && os.MkdirAll(filepath.Dir(path), 0755) == nil {
		_ = os.WriteFile(path, b, 0644)
	}
	return hist
}

// chidaMonthly: unità scritte negli ultimi 30 giorni. Esatte se c'è una foto di 30-31 giorni fa,
// altrimenti (~) la differenza con la foto più vicina ai 30 giorni scalata a 30 giorni.
func chidaMonthly(hist []ssdSnap, now ssdSnap) (units float64, approx, ok bool) {
	const day, month = 86400, 30 * 86400
	ref := -1
	for i := len(hist) - 1; i >= 0; i-- {
		if now.T-hist[i].T >= month {
			ref = i
			break
		}
	}
	if ref < 0 && len(hist) > 0 && now.T-hist[0].T >= day {
		ref = 0
	}
	if ref < 0 || now.W < hist[ref].W {
		return 0, false, false
	}
	age := now.T - hist[ref].T
	units = float64(now.W - hist[ref].W)
	if age <= month+day && age >= month {
		return units, false, true
	}
	return units * month / float64(age), true, true
}
