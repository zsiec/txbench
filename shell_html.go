package main

// THE BENCH — the unified console shell (P0). One CSS-grid "desk": a left RAIL of
// modes, a center STAGE that swaps mode views, and a persistent bottom TRANSPORT
// BAR carrying the live coordinate (selected matrix▸impl▸scenario) + relay state.
// The existing Signal-Bench dashboard is mounted as the GRID mode (its own CSS +
// data island + IIFE embedded as a fragment — no iframe), and the rail switches
// modes with an instant CSS swap. This is the chassis the richer modes hang off.

// shellPage is the console chassis. Tokens are filled by assembleShell with the
// dashboard's own parts (CSS / data island / body / IIFE) so the GRID mode is the
// real Signal-Bench dashboard against one shared DOM — no iframe.
const shellPage = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>THE BENCH · Transit-WPT</title>
__ISLAND__
<style>__DASHCSS__</style>
<style>__SHELLCSS__</style>
</head><body>
<div class="desk">
  <nav class="rail" id="rail">__RAIL__</nav>
  <main class="stage" id="stage">
    <section class="benchmode active" data-mode="grid" id="m-grid">__DASHBODY__</section>
    __MODES__
  </main>
  <footer class="transport">
    <span class="tk">Signal</span>
    <span class="coord" id="coord"><span class="cdim">no cell selected — click a verdict in the grid</span></span>
    <span class="cverdict" id="cverdict"></span>
    <span class="spacer"></span>
    <span class="relay" id="relay"><i></i> Relay · Clean</span>
    <span class="tk">·</span>
    <span class="seed">Seed 0xC0FFEE</span>
  </footer>
</div>
<script>__DASHSCRIPT__</script>
<script>__SHELLJS__</script>
</body></html>`

// shellCSS is the desk layout + instrument chrome, layered AFTER the dashboard's
// own CSS (so its :root tokens are in scope and our body/layout rules win).
const shellCSS = `
  html,body{height:100%;margin:0;overflow:hidden;}
  body{padding-bottom:0 !important;}
  .desk{display:grid;grid-template-columns:66px minmax(0,1fr);grid-template-rows:minmax(0,1fr) 40px;
        grid-template-areas:"rail stage" "transport transport";height:100vh;background:var(--bg);}
  /* ── rail ── */
  .rail{grid-area:rail;display:flex;flex-direction:column;gap:.15rem;padding:.7rem .3rem;
        background:linear-gradient(180deg,var(--panel2),var(--panel));border-right:1px solid var(--line);
        box-shadow:inset -10px 0 16px -14px #000;z-index:5;}
  .rail .brandmark{font-size:.5rem;letter-spacing:.16em;color:var(--phos-dim);text-align:center;margin-bottom:.6rem;line-height:1.3;}
  .rail .rbtn{display:flex;flex-direction:column;align-items:center;gap:.2rem;padding:.55rem .15rem;border:1px solid transparent;
              color:var(--muted);cursor:pointer;font:inherit;background:none;border-radius:3px;transition:background .12s,color .12s,box-shadow .12s;}
  .rail .rbtn .ic{font-size:1.15rem;line-height:1;}
  .rail .rbtn .lb{font-size:.46rem;letter-spacing:.13em;text-transform:uppercase;}
  .rail .rbtn:hover{color:var(--ink);background:rgba(255,255,255,.035);}
  .rail .rbtn.on{color:var(--phos);background:rgba(47,224,138,.08);box-shadow:inset 2px 0 0 var(--phos),0 0 16px -7px var(--phos);}
  .rail .rspacer{flex:1;}
  /* ── stage ── */
  .stage{grid-area:stage;overflow:auto;position:relative;}
  .benchmode{display:none;}
  .benchmode.active{display:block;}
  .benchmode > .wrap{padding-top:1.6rem;}
  /* ── transport bar ── */
  .transport{grid-area:transport;display:flex;align-items:center;gap:1rem;padding:0 1.1rem;
             background:linear-gradient(180deg,var(--panel),var(--bg2));border-top:1px solid var(--line);
             box-shadow:0 -10px 20px -14px var(--phos),inset 0 1px 0 rgba(47,224,138,.06);
             font-size:.62rem;letter-spacing:.1em;z-index:5;}
  .transport .tk{color:var(--faint);text-transform:uppercase;letter-spacing:.26em;font-size:.54rem;}
  .transport .coord{color:var(--ink2);font-variant-numeric:tabular-nums;}
  .transport .coord .cdim{color:var(--faint);font-style:italic;}
  .transport .coord .lib{color:var(--phos);text-shadow:0 0 10px rgba(47,224,138,.4);}
  .transport .coord .scn{color:var(--cyan);}
  .transport .coord .x{color:var(--faint);margin:0 .45em;}
  .transport .cverdict{display:none;font-size:.52rem;letter-spacing:.18em;text-transform:uppercase;
                       padding:.16rem .5rem;border-radius:2px;border:1px solid currentColor;}
  .transport .cverdict.show{display:inline-block;}
  .transport .cverdict.c-pass{color:var(--phos);background:rgba(47,224,138,.08);}
  .transport .cverdict.c-warn{color:var(--amber);background:rgba(241,165,47,.08);}
  .transport .cverdict.c-fail{color:var(--red);background:rgba(255,79,79,.09);}
  .transport .cverdict.c-unsup,.transport .cverdict.c-err{color:var(--muted);background:rgba(255,255,255,.04);}
  .transport .spacer{flex:1;}
  .transport .relay{display:inline-flex;align-items:center;gap:.5em;color:var(--muted);text-transform:uppercase;letter-spacing:.16em;}
  .transport .relay i{width:8px;height:8px;border-radius:50%;background:var(--phos);box-shadow:0 0 9px var(--phos),0 0 2px var(--phos);}
  .transport .relay.impaired i{background:var(--amber);box-shadow:0 0 9px var(--amber);animation:blink 1.6s steps(1) infinite;}
  .transport .seed{color:var(--faint);letter-spacing:.16em;}
  /* ── CELL inspector (the promoted readout — roomy, full-stage) ── */
  .benchmode[data-mode="cell"]{padding:1.5rem 1.7rem 3rem;}
  .cellstage{max-width:880px;margin:0 auto;}
  .cellbar{display:flex;align-items:center;gap:.9rem;margin-bottom:1.3rem;padding-bottom:.9rem;border-bottom:1px solid var(--line);}
  .cellbar .celltitle{font-size:.6rem;letter-spacing:.3em;text-transform:uppercase;color:var(--cyan);}
  .cellbar .cellcoord{font-size:.72rem;color:var(--ink2);letter-spacing:.03em;}
  .cellbar .cellcoord .lib{color:var(--phos);} .cellbar .cellcoord .x{color:var(--faint);margin:0 .35em;} .cellbar .cellcoord .scn{color:var(--cyan);}
  .cellbar button{font:inherit;font-size:.6rem;letter-spacing:.13em;text-transform:uppercase;padding:.42rem .85rem;border:1px solid var(--line);
                  background:var(--panel);color:var(--muted);cursor:pointer;border-radius:2px;transition:background .12s,color .12s,border-color .12s,box-shadow .12s;}
  .cellbar .cellback:hover{color:var(--ink);border-color:var(--ink-dim,var(--muted));}
  .cellbar .cellarm{margin-left:auto;color:var(--phos);border-color:var(--phos-dim);background:rgba(47,224,138,.06);}
  .cellbar .cellarm:hover{background:rgba(47,224,138,.14);box-shadow:0 0 18px -6px var(--phos);}
  .benchmode[data-mode="cell"] .readout{position:static !important;top:auto !important;max-height:none !important;width:auto;
                  border:1px solid var(--line);border-radius:5px;background:linear-gradient(180deg,var(--panel),var(--bg2));box-shadow:0 14px 40px -28px #000;}
  .benchmode[data-mode="cell"] .readout .ro-body{padding:1.2rem 1.3rem;}
  .benchmode[data-mode="cell"] .ro-empty{padding:3.5rem 1rem;text-align:center;line-height:1.9;}
  /* GRID mode: with the readout promoted out, the matrices take the full width */
  .benchmode#m-grid .deck{display:block;}
  /* ── THEATER mode (the resilience curves, relocated into their own stage) ── */
  .benchmode[data-mode="theater"]{padding:1.7rem 1.8rem 3rem;}
  .theaterstage{max-width:1080px;margin:0 auto;}
  /* ── RUN mode (the launcher, relocated into its own stage) ── */
  .benchmode[data-mode="run"]{padding:1.7rem 1.7rem 3rem;}
  .runstage{max-width:880px;margin:0 auto;}
  .runstage .runhead{font-size:.6rem;letter-spacing:.3em;text-transform:uppercase;color:var(--cyan);margin-bottom:.3rem;}
  .runstage .runsub{font-size:.74rem;color:var(--muted);line-height:1.7;margin-bottom:1.3rem;max-width:60ch;}
  .runstage .launcher{margin-top:0;}
  /* ── LIVE + COMPOSE modes (embedded full-page iframes — player / composer) ── */
  .benchmode[data-mode="live"],.benchmode[data-mode="compose"]{padding:0;height:100%;}
  .livewrap{display:flex;flex-direction:column;height:100%;}
  .livebar{display:flex;align-items:center;gap:1rem;padding:.7rem 1.2rem;border-bottom:1px solid var(--line);background:var(--panel);flex:0 0 auto;}
  .livebar .livetitle{font-size:.66rem;letter-spacing:.16em;text-transform:uppercase;color:var(--phos);white-space:nowrap;}
  .livebar .livehint{font-size:.62rem;color:var(--muted);letter-spacing:.03em;}
  .livestage{position:relative;flex:1 1 auto;min-height:0;background:#000;}
  .liveframe{width:100%;height:100%;border:0;display:block;}
  .liveboot{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:.7rem;text-align:center;color:var(--muted);padding:2rem;}
  .liveboot .ic{font-size:2.7rem;color:var(--phos-dim);filter:drop-shadow(0 0 12px rgba(47,224,138,.3));}
  .liveboot .ic.spin{animation:spin 1.1s linear infinite;}
  .liveboot h2{color:var(--ink2);font-size:1.2rem;letter-spacing:.04em;margin:0;}
  .liveboot p{font-size:.78rem;line-height:1.75;max-width:54ch;color:var(--muted);}
  .liveboot .livego{margin-top:.5rem;font:inherit;font-size:.62rem;letter-spacing:.16em;text-transform:uppercase;
                    padding:.55rem 1.15rem;border:1px solid var(--phos-dim);background:rgba(47,224,138,.07);color:var(--phos);cursor:pointer;border-radius:2px;transition:.12s;}
  .liveboot .livego:hover{background:rgba(47,224,138,.16);box-shadow:0 0 20px -6px var(--phos);}
  .liveboot .err{color:var(--red);}
  @keyframes spin{to{transform:rotate(360deg);}}
  /* ── mode placeholders (richer modes land here next) ── */
  .bmph{max-width:640px;margin:13vh auto 0;text-align:center;color:var(--muted);padding:2rem;}
  .bmph .ic{font-size:2.6rem;color:var(--phos-dim);display:block;margin-bottom:1.1rem;filter:drop-shadow(0 0 12px rgba(47,224,138,.3));}
  .bmph h2{color:var(--ink2);font-size:1.25rem;letter-spacing:.05em;margin:0 0 .7rem;}
  .bmph p{font-size:.8rem;line-height:1.75;color:var(--muted);}
  .bmph .soon{margin-top:1.4rem;font-size:.58rem;letter-spacing:.24em;text-transform:uppercase;color:var(--amber);
              border:1px solid #5a4520;border-radius:2px;padding:.3rem .7rem;display:inline-block;background:rgba(241,165,47,.05);}
`

// shellRail is the mode rail. Each .rbtn carries data-mode; the GRID mode is the
// live dashboard, the rest are staged for the next build phases.
const shellRail = `
  <div class="brandmark">THE<br>BENCH</div>
  <button class="rbtn on" data-mode="grid"><span class="ic">▦</span><span class="lb">Grid</span></button>
  <button class="rbtn" data-mode="cell"><span class="ic">◉</span><span class="lb">Cell</span></button>
  <button class="rbtn" data-mode="live"><span class="ic">▶</span><span class="lb">Live</span></button>
  <button class="rbtn" data-mode="theater"><span class="ic">◳</span><span class="lb">Theater</span></button>
  <button class="rbtn" data-mode="compose"><span class="ic">✎</span><span class="lb">Compose</span></button>
  <span class="rspacer"></span>
  <button class="rbtn" data-mode="run"><span class="ic">⚡</span><span class="lb">Run</span></button>
`

// shellModes are the non-grid mode panels (placeholders for now; the spine flow
// — cell inspector, live video tuning, resilience theater — fills these next).
const shellModes = `
  <section class="benchmode" data-mode="cell" id="m-cell"></section>
  <section class="benchmode" data-mode="live" id="m-live"><div class="livewrap">
    <div class="livebar"><span class="livetitle">▶ Live · tune the signal</span>
      <span class="livehint">drag the impairment faders (top-right of the player) — the real picture freezes &amp; desyncs through the relay</span></div>
    <div class="livestage" id="livestage">
      <div class="liveboot" id="liveboot"><span class="ic">▶</span><h2>Live session idle</h2>
        <p>Boot Prism's real WebCodecs player with its decoded picture flowing through a swappable impair relay. Then drag loss / burst / delay and watch the actual rendered frames freeze, tear, and fall behind the audio — live.</p>
        <button class="livego" id="livego">▶ Start live session</button></div>
      <iframe class="liveframe" id="liveframe" allow="cross-origin-isolated; autoplay; fullscreen" hidden></iframe>
    </div></div></section>
  <section class="benchmode" data-mode="theater" id="m-theater"></section>
  <section class="benchmode" data-mode="compose" id="m-compose"><div class="livewrap">
    <div class="livebar"><span class="livetitle">✎ Compose · author cold</span>
      <span class="livehint">tune an impairment — the deterministic engine shows the realized fate of every packet (same seed → identical strip)</span></div>
    <div class="livestage"><iframe class="liveframe" id="composeframe" data-src="/compose"></iframe></div></div></section>
  <section class="benchmode" data-mode="run" id="m-run"></section>
`

// shellJS wires the rail (instant CSS-swap mode switching, hash-routed) and the
// transport-bar coordinate, which mirrors the dashboard's current selection.
const shellJS = `
(function(){
  "use strict";
  var rail=document.getElementById("rail"), coord=document.getElementById("coord"), relay=document.getElementById("relay");
  function setMode(m){
    if(!document.querySelector('.benchmode[data-mode="'+m+'"]')) m="grid";
    document.querySelectorAll(".rbtn").forEach(function(b){ b.classList.toggle("on", b.dataset.mode===m); });
    document.querySelectorAll(".benchmode").forEach(function(s){ s.classList.toggle("active", s.dataset.mode===m); });
    if(location.hash.slice(1)!==m) history.replaceState(null,"","#"+m);
    if(m==="compose"){ var cf=document.getElementById("composeframe"); if(cf && !cf.src) cf.src=cf.dataset.src; } // lazy-load the composer
  }
  rail.addEventListener("click", function(e){ var b=e.target.closest(".rbtn"); if(b) setMode(b.dataset.mode); });
  window.addEventListener("hashchange", function(){ setMode(location.hash.slice(1)||"grid"); });

  // ── Promote the dashboard readout into the CELL mode ──
  // Relocate the #readout node into a roomy full-stage inspector and hide the now
  // -empty grid aside so the matrices use full width. showReadout targets #readout
  // by id, so it keeps rendering into the same node wherever it lives.
  var ro=document.getElementById("readout"), cell=document.getElementById("m-cell"), cellCoord=null;
  if(ro && cell){
    var aside=ro.closest("aside"); if(aside) aside.style.display="none";
    var stage=document.createElement("div"); stage.className="cellstage";
    stage.innerHTML='<div class="cellbar"><span class="celltitle">Cell</span>'+
      '<span class="cellcoord" id="cellcoord"><span class="cdim" style="color:var(--faint);font-style:italic">no cell selected</span></span>'+
      '<button class="cellback">⟵ Grid</button><button class="cellarm">▶ Arm on relay</button></div>';
    stage.appendChild(ro);
    cell.appendChild(stage);
    cellCoord=document.getElementById("cellcoord");
    stage.querySelector(".cellback").addEventListener("click", function(){ setMode("grid"); });
    stage.querySelector(".cellarm").addEventListener("click", function(){ setMode("live"); liveStart(); });
  }
  // ── Relocate the Resilience Theater into the THEATER mode ──
  var theater=document.getElementById("theater"), theaterPanel=document.getElementById("m-theater");
  if(theater && theaterPanel){
    theater.style.display="";
    var twrap=document.createElement("div"); twrap.className="theaterstage";
    twrap.appendChild(theater);
    theaterPanel.appendChild(twrap);
  }

  // ── Relocate the run-launcher into the RUN mode ──
  // buildLauncher() (in the dashboard IIFE) fills #launcher async once /api/run/
  // targets responds; it targets the node by id, so moving it here is safe.
  var launcher=document.getElementById("launcher"), runPanel=document.getElementById("m-run");
  if(launcher && runPanel){
    var rwrap=document.createElement("div"); rwrap.className="runstage";
    rwrap.innerHTML='<div class="runhead">Run</div><div class="runsub">Launch any capability matrix as a subprocess against the seeded relay and watch its console stream; the grid reloads with fresh verdicts when it finishes.</div>';
    rwrap.appendChild(launcher); launcher.style.display="";
    runPanel.appendChild(rwrap);
  }
  setMode((location.hash||"#grid").slice(1)||"grid");

  // Mirror the selected cell into the transport-bar coordinate + verdict chip and
  // the cell-inspector header, and land on the CELL inspector on selection. The
  // dashboard's showReadout writes a .ro-coord into #readout on every cell click.
  var cverdict=document.getElementById("cverdict");
  if(ro){
    new MutationObserver(function(){
      var c=ro.querySelector(".ro-coord"); if(!c) return;
      var lib=c.querySelector(".lib"), scn=c.querySelector(".scn"), pill=ro.querySelector(".v-pill");
      if(!lib||!scn) return;
      var crumb='<span class="lib">'+lib.textContent+'</span><span class="x">▸</span><span class="scn">'+scn.textContent+'</span>';
      coord.innerHTML=crumb;
      if(cellCoord) cellCoord.innerHTML=crumb;
      // the selected cell's rollup is a verdict CHIP on the coordinate — the relay
      // LED stays a property of the LIVE relay (clean until a cell is armed in LIVE).
      var m=pill?(pill.className.match(/c-\w+/)||[])[0]:"";
      cverdict.className="cverdict show "+(m||"");
      cverdict.textContent=pill?pill.textContent:"";
      if(location.hash.slice(1)!=="cell") setMode("cell"); // drill in on select
    }).observe(ro,{childList:true,subtree:true});
  }

  // ── LIVE: boot the embedded player on demand (Prism video through the relay +
  // toxic faders), then iframe it. Lazy + idempotent; pollable while warming up.
  var liveBooting=false, liveUp=false;
  function liveStart(){
    if(liveUp||liveBooting) return; liveBooting=true;
    var boot=document.getElementById("liveboot"), frame=document.getElementById("liveframe");
    if(boot) boot.innerHTML='<span class="ic spin">◐</span><h2>Warming up the live pipeline…</h2>'+
      '<p>Booting Prism, pushing the clip, and putting a relay in front of the WebTransport port — a few seconds.</p>';
    (function poll(){
      fetch("/api/live/start",{method:"POST"}).then(function(r){return r.json();}).then(function(s){
        if(s.url){ liveUp=true; liveBooting=false; frame.src=s.url; frame.hidden=false; if(boot) boot.style.display="none"; }
        else if(s.error){ liveBooting=false; if(boot) boot.innerHTML='<span class="ic err">⚠</span><h2 class="err">Live session unavailable</h2><p>'+s.error+'</p>'; }
        else setTimeout(poll,1000);
      }).catch(function(){ setTimeout(poll,1500); });
    })();
  }
  var livego=document.getElementById("livego"); if(livego) livego.addEventListener("click", liveStart);
})();
`
