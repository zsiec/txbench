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
  .rail{grid-area:rail;display:flex;flex-direction:column;gap:.1rem;padding:.7rem .3rem;
        background:var(--panel2);border-right:1px solid var(--line2);z-index:5;}
  .rail .brandmark{font-size:.46rem;letter-spacing:.16em;color:var(--ink2);font-weight:700;text-align:center;margin-bottom:.7rem;line-height:1.3;}
  .rail .rbtn{display:flex;flex-direction:column;align-items:center;gap:.22rem;padding:.55rem .15rem;border:1px solid transparent;
              color:var(--muted);cursor:pointer;font:inherit;background:none;border-radius:0;transition:background .12s,color .12s;position:relative;}
  .rail .rbtn .ic{font-size:1.1rem;line-height:1;}
  .rail .rbtn .lb{font-size:.46rem;letter-spacing:.12em;text-transform:uppercase;}
  .rail .rbtn:hover{color:var(--ink2);background:rgba(0,0,0,.04);}
  .rail .rbtn.on{color:var(--ink2);background:var(--panel);box-shadow:inset 2px 0 0 var(--accent);}
  .rail .rspacer{flex:1;}
  /* ── stage ── */
  .stage{grid-area:stage;overflow:auto;position:relative;}
  .benchmode{display:none;}
  .benchmode.active{display:block;}
  .benchmode > .wrap{padding-top:1.6rem;}
  /* ── transport bar ── */
  .transport{grid-area:transport;display:flex;align-items:center;gap:1rem;padding:0 1.1rem;
             background:var(--panel);border-top:1px solid var(--line2);
             font-size:.6rem;letter-spacing:.06em;z-index:5;}
  .transport .tk{color:var(--faint);text-transform:uppercase;letter-spacing:.22em;font-size:.52rem;}
  .transport .coord{color:var(--ink2);font-variant-numeric:tabular-nums;font-family:var(--mono);}
  .transport .coord .cdim{color:var(--faint);font-style:italic;}
  .transport .coord .lib{color:var(--ink2);font-weight:600;}
  .transport .coord .scn{color:var(--accent);}
  .transport .coord .x{color:var(--faint);margin:0 .45em;}
  .transport .cverdict{display:none;font-size:.5rem;letter-spacing:.16em;text-transform:uppercase;
                       padding:.16rem .5rem;border-radius:0;border:1px solid currentColor;}
  .transport .cverdict.show{display:inline-block;}
  .transport .cverdict.c-pass{color:var(--phos);}
  .transport .cverdict.c-warn{color:var(--amber);}
  .transport .cverdict.c-fail{color:var(--red);}
  .transport .cverdict.c-unsup,.transport .cverdict.c-err{color:var(--muted);}
  .transport .spacer{flex:1;}
  .transport .relay{display:inline-flex;align-items:center;gap:.5em;color:var(--muted);text-transform:uppercase;letter-spacing:.14em;}
  .transport .relay i{width:7px;height:7px;border-radius:50%;background:var(--phos);}
  .transport .relay.impaired i{background:var(--amber);}
  .transport .seed{color:var(--faint);letter-spacing:.14em;font-family:var(--mono);}
  /* ── CELL inspector (the promoted readout — roomy, full-stage) ── */
  .benchmode[data-mode="cell"]{padding:1.6rem 1.8rem 3rem;}
  .cellstage{max-width:880px;margin:0 auto;}
  .cellbar{display:flex;align-items:center;gap:.9rem;margin-bottom:1.3rem;padding-bottom:.9rem;border-bottom:1px solid var(--ink2);}
  .cellbar .celltitle{font-size:.58rem;letter-spacing:.28em;text-transform:uppercase;color:var(--accent);font-weight:600;}
  .cellbar .cellcoord{font-size:.74rem;color:var(--ink2);letter-spacing:0;font-family:var(--mono);}
  .cellbar .cellcoord .lib{color:var(--ink2);font-weight:600;} .cellbar .cellcoord .x{color:var(--faint);margin:0 .35em;} .cellbar .cellcoord .scn{color:var(--accent);}
  .cellbar button{font:inherit;font-size:.58rem;letter-spacing:.12em;text-transform:uppercase;padding:.44rem .9rem;border:1px solid var(--line2);
                  background:var(--panel);color:var(--muted);cursor:pointer;border-radius:0;transition:background .12s,color .12s,border-color .12s;}
  .cellbar .cellback:hover{color:var(--ink2);border-color:var(--ink2);}
  .cellbar .cellarm{margin-left:auto;color:var(--accent);border-color:var(--accent);background:var(--panel);}
  .cellbar .cellarm:hover{background:var(--accent);color:#fff;}
  .benchmode[data-mode="cell"] .readout{position:static !important;top:auto !important;max-height:none !important;width:auto;
                  border:1px solid var(--line2);border-radius:0;background:var(--panel);}
  .benchmode[data-mode="cell"] .readout .ro-body{padding:1.2rem 1.3rem;}
  .benchmode[data-mode="cell"] .ro-empty{padding:3.5rem 1rem;text-align:center;line-height:1.9;}
  /* GRID mode: with the readout promoted out, the matrices take the full width */
  .benchmode#m-grid .deck{display:block;}
  /* ── THEATER mode (the resilience curves, relocated into their own stage) ── */
  .benchmode[data-mode="theater"]{padding:1.7rem 1.8rem 3rem;}
  .theaterstage{max-width:1080px;margin:0 auto;}
  /* ── RUN mode (the launcher, relocated into its own stage) ── */
  .benchmode[data-mode="run"]{padding:1.8rem 1.8rem 3rem;}
  .runstage{max-width:880px;margin:0 auto;}
  .runstage .runhead{font-size:.58rem;letter-spacing:.28em;text-transform:uppercase;color:var(--accent);margin-bottom:.35rem;font-weight:600;}
  .runstage .runsub{font-size:.74rem;color:var(--muted);line-height:1.7;margin-bottom:1.3rem;max-width:60ch;}
  .runstage .launcher{margin-top:0;}
  /* ── LIVE + COMPOSE modes (embedded full-page iframes — player / composer) ── */
  .benchmode[data-mode="live"],.benchmode[data-mode="compose"],.benchmode[data-mode="compare"]{padding:0;height:100%;}
  /* COMPARE (bake-off) */
  .cmpwrap{display:flex;flex-direction:column;height:100%;}
  .cmpsubs{display:inline-flex;align-items:center;gap:.7rem;flex-wrap:wrap;}
  .cmpsub{font:inherit;font-size:.55rem;letter-spacing:.06em;padding:.26rem .5rem;border:1px solid var(--line2);background:var(--panel);color:var(--muted);cursor:pointer;margin-left:-1px;}
  .cmpsubs .lpgrp .cmpsub:first-of-type{margin-left:0;}
  .cmpsub:hover{color:var(--ink2);border-color:var(--ink2);z-index:1;position:relative;}
  .cmpsub.on{color:#fff;background:var(--accent);border-color:var(--accent);z-index:2;position:relative;}
  .cmpgo{font:inherit;font-size:.58rem;letter-spacing:.1em;text-transform:uppercase;padding:.3rem .8rem;border:1px solid var(--accent);background:transparent;color:var(--accent);cursor:pointer;}
  .cmpgo:hover{background:var(--accent);color:#fff;}
  .cmpimpair{display:flex;flex-wrap:wrap;align-items:center;gap:.4rem 1rem;padding:.5rem 1.2rem;border-bottom:1px solid var(--line2);background:var(--panel);flex:0 0 auto;}
  .cmpimpair .cmpil{font-size:.5rem;letter-spacing:.16em;text-transform:uppercase;color:var(--accent);font-weight:600;white-space:nowrap;}
  .cmppal{display:inline-flex;gap:.3rem;flex-wrap:wrap;}
  .cmppalb{font:inherit;font-size:.54rem;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);background:var(--panel2);border:1px solid var(--line2);padding:.24rem .42rem;cursor:pointer;}
  .cmppalb:hover{border-color:var(--accent);color:var(--accent);}
  .cmptox{display:inline-flex;flex-wrap:wrap;gap:.45rem 1rem;align-items:center;}
  .cmpk{display:inline-flex;align-items:center;gap:.4rem;}
  .cmpk label{font-size:.46rem;letter-spacing:.1em;text-transform:uppercase;color:var(--faint);white-space:nowrap;}
  .cmpk label b{color:var(--ink2);font-family:var(--mono);font-variant-numeric:tabular-nums;margin-left:.4em;}
  .cmpk input[type=range]{width:92px;height:13px;cursor:pointer;margin:0;}
  .cmprm{font:inherit;color:#ff4f57;background:none;border:none;cursor:pointer;font-size:.62rem;padding:0 .1rem;}
  .cmpgrid{flex:1;display:grid;grid-template-columns:1fr 1fr;gap:2px;background:#0a0a0a;overflow:hidden;min-height:0;}
  .cmpgrid.n1{grid-template-columns:1fr;}
  .cmppane{position:relative;background:#000;overflow:hidden;min-height:0;}
  .cmppane iframe{width:100%;height:100%;border:0;display:block;}
  .cmplabel{position:absolute;top:6px;left:8px;z-index:6;font-size:.58rem;letter-spacing:.1em;text-transform:uppercase;color:#fff;background:rgba(8,11,14,.7);border:1px solid #1f9a60;padding:.2rem .5rem;pointer-events:none;}
  .cmpidle{grid-column:1/-1;display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center;gap:.6rem;color:var(--muted);padding:3rem;}
  .cmpidle .ic{font-size:2.2rem;color:var(--accent);} .cmpidle .ic.spin{animation:spin 1s linear infinite;}
  .cmpidle h2{font-size:.9rem;color:var(--ink2);font-weight:600;letter-spacing:.02em;} .cmpidle h2.err{color:#ff4f57;}
  .cmpidle p{font-size:.66rem;max-width:46ch;line-height:1.7;}
  .livewrap{display:flex;flex-direction:column;height:100%;}
  .livebar{display:flex;align-items:center;gap:1rem;padding:.7rem 1.2rem;border-bottom:1px solid var(--line2);background:var(--panel2);flex:0 0 auto;}
  .livebar .livetitle{font-size:.62rem;letter-spacing:.16em;text-transform:uppercase;color:var(--accent);white-space:nowrap;font-weight:600;}
  .livebar .liveproto{display:inline-flex;align-items:center;gap:.7rem;}
  .livebar .liveproto .lplabel{font-size:.52rem;letter-spacing:.18em;text-transform:uppercase;color:var(--faint);}
  .livebar .lpgrp{display:inline-flex;align-items:center;}
  .livebar .lpfam{font-size:.46rem;letter-spacing:.14em;text-transform:uppercase;color:var(--faint);margin-right:.35rem;}
  .livebar .lpbtn{font:inherit;font-size:.55rem;letter-spacing:.06em;padding:.26rem .55rem;border:1px solid var(--line2);
                  background:var(--panel);color:var(--muted);cursor:pointer;border-radius:0;margin-left:-1px;}
  .livebar .lpgrp .lpbtn:first-of-type{margin-left:0;}
  .livebar .lpbtn:hover{color:var(--ink2);border-color:var(--ink2);z-index:1;position:relative;}
  .livebar .lpbtn.on{color:#fff;background:var(--accent);border-color:var(--accent);z-index:2;position:relative;}
  .livebar .livehint{font-size:.62rem;color:var(--muted);letter-spacing:.02em;}
  /* per-impl parameter lab */
  .liveparams{display:flex;flex-wrap:wrap;align-items:flex-end;gap:.5rem 1.05rem;padding:.55rem 1.2rem;border-bottom:1px solid var(--line2);background:var(--panel);flex:0 0 auto;}
  .liveparams:empty{display:none;}
  .liveparams .lphdr{display:flex;flex-direction:column;gap:.12rem;align-self:center;margin-right:.35rem;white-space:nowrap;}
  .liveparams .lphdr b{font-size:.5rem;letter-spacing:.16em;text-transform:uppercase;color:var(--accent);font-weight:700;}
  .liveparams .lphdr span{font-size:.46rem;letter-spacing:.04em;color:var(--faint);}
  .lpk{display:inline-flex;flex-direction:column;gap:.22rem;}
  .lpk>label{font-size:.46rem;letter-spacing:.12em;text-transform:uppercase;color:var(--faint);white-space:nowrap;display:flex;justify-content:space-between;gap:.6em;cursor:help;}
  .lpk>label .lpval{color:var(--ink2);font-family:var(--mono);font-variant-numeric:tabular-nums;letter-spacing:0;text-transform:none;}
  .lpk input[type=range]{width:94px;height:13px;accent-color:var(--accent);cursor:pointer;margin:0;}
  .lpk select{font:inherit;font-size:.52rem;background:var(--panel2);color:var(--ink2);border:1px solid var(--line2);padding:.16rem .3rem;cursor:pointer;}
  .lpk .lptog{font:inherit;font-size:.5rem;letter-spacing:.1em;padding:.22rem 0;width:94px;border:1px solid var(--line2);background:var(--panel2);color:var(--faint);cursor:pointer;text-transform:uppercase;}
  .lpk .lptog.on{color:#fff;background:var(--accent);border-color:var(--accent);}
  .liveparams .lpact{display:inline-flex;align-items:center;gap:.7rem;margin-left:auto;align-self:center;}
  .lpapply{font:inherit;font-size:.52rem;letter-spacing:.1em;text-transform:uppercase;padding:.34rem .85rem;border:1px solid var(--line2);background:transparent;color:var(--faint);cursor:pointer;}
  .lpapply.dirty{border-color:var(--accent);background:var(--accent);color:#fff;}
  .lpreset{font:inherit;font-size:.5rem;letter-spacing:.05em;color:var(--faint);background:none;border:none;cursor:pointer;text-decoration:underline;}
  .lpreset:hover,.lpapply:hover{color:var(--ink2);} .lpapply.dirty:hover{color:#fff;}
  .livestage{position:relative;flex:1 1 auto;min-height:0;background:var(--bg2);}
  .liveframe{width:100%;height:100%;border:0;display:block;}
  .liveboot{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:.7rem;text-align:center;color:var(--muted);padding:2rem;}
  .liveboot .ic{font-size:2.6rem;color:var(--ink2);}
  .liveboot .ic.spin{animation:spin 1.1s linear infinite;color:var(--accent);}
  .liveboot h2{color:var(--ink2);font-size:1.2rem;letter-spacing:-.01em;margin:0;font-weight:700;}
  .liveboot p{font-size:.78rem;line-height:1.75;max-width:54ch;color:var(--muted);}
  .liveboot .livego{margin-top:.5rem;font:inherit;font-size:.6rem;letter-spacing:.14em;text-transform:uppercase;
                    padding:.6rem 1.2rem;border:1px solid var(--accent);background:var(--panel);color:var(--accent);cursor:pointer;border-radius:0;transition:.12s;}
  .liveboot .livego:hover{background:var(--accent);color:#fff;}
  .liveboot .err{color:var(--red);}
  @keyframes spin{to{transform:rotate(360deg);}}
  /* ── mode placeholders ── */
  .bmph{max-width:640px;margin:13vh auto 0;text-align:center;color:var(--muted);padding:2rem;}
  .bmph .ic{font-size:2.5rem;color:var(--ink2);display:block;margin-bottom:1.1rem;}
  .bmph h2{color:var(--ink2);font-size:1.25rem;letter-spacing:-.01em;margin:0 0 .7rem;font-weight:700;}
  .bmph p{font-size:.8rem;line-height:1.75;color:var(--muted);}
  .bmph .soon{margin-top:1.4rem;font-size:.56rem;letter-spacing:.22em;text-transform:uppercase;color:var(--amber);
              border:1px solid var(--line2);border-radius:0;padding:.3rem .7rem;display:inline-block;}
`

// shellRail is the mode rail. Each .rbtn carries data-mode; the GRID mode is the
// live dashboard, the rest are staged for the next build phases.
const shellRail = `
  <div class="brandmark">THE<br>BENCH</div>
  <button class="rbtn on" data-mode="grid"><span class="ic">▦</span><span class="lb">Grid</span></button>
  <button class="rbtn" data-mode="cell"><span class="ic">◉</span><span class="lb">Cell</span></button>
  <button class="rbtn" data-mode="live"><span class="ic">▶</span><span class="lb">Live</span></button>
  <button class="rbtn" data-mode="compare"><span class="ic">⊞</span><span class="lb">Compare</span></button>
  <button class="rbtn" data-mode="theater"><span class="ic">◳</span><span class="lb">Theater</span></button>
  <button class="rbtn" data-mode="compose"><span class="ic">✎</span><span class="lb">Compose</span></button>
  <span class="rspacer"></span>
  <button class="rbtn" data-mode="run"><span class="ic">↯</span><span class="lb">Run</span></button>
`

// shellModes are the non-grid mode panels (placeholders for now; the spine flow
// — cell inspector, live video tuning, resilience theater — fills these next).
const shellModes = `
  <section class="benchmode" data-mode="cell" id="m-cell"></section>
  <section class="benchmode" data-mode="live" id="m-live"><div class="livewrap">
    <div class="livebar"><span class="livetitle">▶ Live · tune the signal</span>
      <span class="liveproto" id="liveproto"><span class="lplabel">impl</span>
        <span class="lpgrp"><span class="lpfam">SRT</span><button class="lpbtn on" data-impl="gosrt">gosrt</button><button class="lpbtn" data-impl="srtgo">srtgo</button><button class="lpbtn" data-impl="libsrt">libsrt</button><button class="lpbtn" data-impl="srtrust">srtrust</button></span>
        <span class="lpgrp"><span class="lpfam">RIST</span><button class="lpbtn" data-impl="ristgo">ristgo</button><button class="lpbtn" data-impl="librist">librist</button><button class="lpbtn" data-impl="ristrust">ristrust</button></span>
        <span class="lpgrp"><span class="lpfam">MoQ</span><button class="lpbtn" data-impl="prism">Prism</button></span></span>
      <span class="livehint" id="livehint">impair the SRT contribution (first mile) via gosrt — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean</span></div>
    <div class="liveparams" id="liveparams"></div>
    <div class="livestage" id="livestage">
      <div class="liveboot" id="liveboot"><span class="ic">▶</span><h2>Live session idle</h2>
        <p>Boot Prism's real WebCodecs player with its decoded picture flowing through a swappable impair relay. Then drag loss / burst / delay and watch the actual rendered frames freeze, tear, and fall behind the audio — live.</p>
        <button class="livego" id="livego">▶ Start live session</button></div>
      <iframe class="liveframe" id="liveframe" allow="cross-origin-isolated; autoplay; fullscreen" hidden></iframe>
    </div></div></section>
  <section class="benchmode" data-mode="compare" id="m-compare"><div class="cmpwrap">
    <div class="livebar"><span class="livetitle">⊞ Bake-off · same test, side by side</span>
      <span class="cmpsubs" id="cmpsubs">
        <span class="lpgrp"><span class="lpfam">SRT</span><button class="cmpsub" data-impl="gosrt">gosrt</button><button class="cmpsub" data-impl="srtgo">srtgo</button><button class="cmpsub" data-impl="libsrt">libsrt</button><button class="cmpsub" data-impl="srtrust">srtrust</button></span>
        <span class="lpgrp"><span class="lpfam">RIST</span><button class="cmpsub" data-impl="ristgo">ristgo</button><button class="cmpsub" data-impl="librist">librist</button><button class="cmpsub" data-impl="ristrust">ristrust</button></span>
        <span class="lpgrp"><span class="lpfam">MoQ</span><button class="cmpsub" data-impl="prism">Prism</button></span></span>
      <button class="cmpgo" id="cmpgo">▶ Run bake-off</button>
      <span class="livehint" id="cmphint">pick 2–4 subjects — they all face one shared impairment</span></div>
    <div class="cmpimpair" id="cmpimpair"></div>
    <div class="cmpgrid" id="cmpgrid">
      <div class="cmpidle" id="cmpidle"><span class="ic">⊞</span><h2>Bake-off idle</h2>
        <p>Pick 2–4 implementations above and hit Run. Each gets its own Prism + impaired leg, all driven by one shared impairment (same seed) — drag a fader and watch which transport holds and which breaks first, each with its own fate-strip timeline.</p></div>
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

  // ── LIVE: boot the embedded player (clean MoQ downlink) + the impaired
  // contribution leg in the selected protocol; switching protocol re-arms the
  // pipeline. Pollable while warming up; a newer selection supersedes the poll.
  var liveUp=false, liveImpl="gosrt";
  var liveHints={
    gosrt:"impair the SRT contribution (first mile) via gosrt — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    srtgo:"impair the SRT contribution (first mile) via srtgo (libsrt binding) — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    libsrt:"impair the SRT contribution (first mile) via libsrt (reference C++, ffmpeg) — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    srtrust:"impair the SRT contribution (first mile) via srtrust (Rust) — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    ristgo:"impair the RIST contribution (first mile) via ristgo — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    librist:"impair the RIST contribution (first mile) via libRIST (reference C, ristsender/ristreceiver) — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    ristrust:"impair the RIST contribution (first mile) via ristrust (Rust) — its ARQ recovers until you exceed the budget; the MoQ downlink stays clean",
    prism:"impair the MoQ delivery (downlink) via Prism — QUIC's reliable streams HOL-block under burst, the picture collapses & desyncs; the contribution is clean"
  };
  // per-impl parameter lab: controls fetched from /api/live/params. Changing a
  // knob re-arms the leg (transport config is connection-time) while the toxic
  // faders stay hot; values persist per impl, so switching back restores them.
  var LIVE_SPEC={}, liveVals={}, liveDirty=false;
  var liveFam={gosrt:"SRT",srtgo:"SRT",libsrt:"SRT",srtrust:"SRT",ristgo:"RIST",librist:"RIST",ristrust:"RIST",prism:"MoQ"};
  function lpEsc(s){ return (""+s).replace(/&/g,"&amp;").replace(/</g,"&lt;").replace(/>/g,"&gt;").replace(/"/g,"&quot;"); }
  function implVals(impl){
    if(!liveVals[impl]){ var v={}; (LIVE_SPEC[impl]||[]).forEach(function(p){ v[p.key]=p.def; }); liveVals[impl]=v; }
    return liveVals[impl];
  }
  function paramQS(impl){ var v=liveVals[impl]||{}, s=""; for(var k in v){ s+="&p_"+k+"="+encodeURIComponent(v[k]); } return s; }
  function lpFmt(p,val){ return val+(p.unit?(" "+p.unit):""); }
  function lpDirty(d){ liveDirty=d; var a=document.getElementById("lpapply"); if(a) a.classList.toggle("dirty",d); }
  function renderParams(impl){
    var box=document.getElementById("liveparams"); if(!box) return;
    var spec=LIVE_SPEC[impl]; if(!spec){ box.innerHTML=""; return; }
    var v=implVals(impl);
    // RIST profiles gate which knobs exist: a knob with a 'prof' list shows only
    // when the selected profile is in it (Simple = ARQ; Main +enc; Advanced +fec).
    var prof=v.profile||"";
    var vis=spec.filter(function(p){ return !p.prof||!p.prof.length||(prof&&p.prof.indexOf(prof)>=0); });
    var hidden=spec.length-vis.length;
    var sub=(liveFam[impl]||"")+" · "+vis.length+" knob"+(vis.length!==1?"s":"");
    if(hidden>0) sub+=" · +"+hidden+" under higher profiles";
    var h='<div class="lphdr"><b>Tune · '+lpEsc(impl)+'</b><span>'+sub+'</span></div>';
    vis.forEach(function(p){
      var cur=v[p.key];
      if(p.kind==="range"){
        h+='<div class="lpk"><label title="'+lpEsc(p.help)+'">'+lpEsc(p.label)+'<span class="lpval" id="lv_'+p.key+'">'+lpEsc(lpFmt(p,cur))+'</span></label>'+
           '<input type="range" id="li_'+p.key+'" min="'+p.min+'" max="'+p.max+'" step="'+(p.step||1)+'" value="'+lpEsc(cur)+'"></div>';
      } else if(p.kind==="select"){
        var o=""; (p.opts||[]).forEach(function(x){ o+='<option value="'+lpEsc(x)+'"'+(x===cur?" selected":"")+'>'+lpEsc(x)+'</option>'; });
        h+='<div class="lpk"><label title="'+lpEsc(p.help)+'">'+lpEsc(p.label)+'</label><select id="li_'+p.key+'">'+o+'</select></div>';
      } else {
        var on=(cur==="on"||cur===true||cur==="true");
        h+='<div class="lpk"><label title="'+lpEsc(p.help)+'">'+lpEsc(p.label)+'</label><button class="lptog'+(on?" on":"")+'" id="li_'+p.key+'">'+(on?"On":"Off")+'</button></div>';
      }
    });
    h+='<div class="lpact"><button class="lpreset" id="lpreset">reset</button><button class="lpapply" id="lpapply">apply</button></div>';
    box.innerHTML=h;
    vis.forEach(function(p){
      var el=document.getElementById("li_"+p.key); if(!el) return;
      if(p.kind==="range"){ el.addEventListener("input",function(){ v[p.key]=el.value; var lv=document.getElementById("lv_"+p.key); if(lv) lv.textContent=lpFmt(p,el.value); lpDirty(true); }); }
      else if(p.kind==="select"){ el.addEventListener("change",function(){ v[p.key]=el.value; if(p.key==="profile") renderParams(impl); lpDirty(true); }); }
      else { el.addEventListener("click",function(){ var on=el.classList.toggle("on"); el.textContent=on?"On":"Off"; v[p.key]=on?"on":"off"; lpDirty(true); }); }
    });
    document.getElementById("lpapply").addEventListener("click",function(){ if(liveDirty) liveStart(impl); });
    document.getElementById("lpreset").addEventListener("click",function(){ delete liveVals[impl]; implVals(impl); renderParams(impl); lpDirty(true); });
    lpDirty(false);
  }

  function liveStart(impl){
    if(impl) liveImpl=impl;
    var my=liveImpl, boot=document.getElementById("liveboot"), frame=document.getElementById("liveframe");
    document.querySelectorAll(".lpbtn").forEach(function(b){ b.classList.toggle("on", b.dataset.impl===liveImpl); });
    var hint=document.getElementById("livehint"); if(hint) hint.textContent=liveHints[liveImpl]||liveHints.gosrt;
    renderParams(my);
    liveUp=false;
    if(frame) frame.hidden=true;
    if(boot){ boot.style.display=""; boot.innerHTML='<span class="ic spin">◐</span><h2>Arming '+my+'…</h2>'+
      '<p>Booting Prism (clean MoQ downlink) and the impaired leg run by '+my+' — a few seconds.</p>'; }
    (function poll(){
      if(my!==liveImpl) return; // superseded by a newer selection
      fetch("/api/live/start?impl="+my+paramQS(my),{method:"POST"}).then(function(r){return r.json();}).then(function(s){
        if(my!==liveImpl) return;
        if(s.url && s.impl===my){ liveUp=true; frame.src=s.url; frame.hidden=false; if(boot) boot.style.display="none"; lpDirty(false); }
        else if(s.error){ if(boot) boot.innerHTML='<span class="ic err">⚠</span><h2 class="err">Live session unavailable</h2><p>'+s.error+'</p>'; }
        else setTimeout(poll,1000);
      }).catch(function(){ setTimeout(poll,1500); });
    })();
  }
  document.querySelectorAll(".lpbtn").forEach(function(b){ b.addEventListener("click", function(){ if(b.dataset.impl!==liveImpl) liveStart(b.dataset.impl); }); });
  var livego=document.getElementById("livego"); if(livego) livego.addEventListener("click", function(){ liveStart(liveImpl); });
  fetch("/api/live/params").then(function(r){return r.json();}).then(function(spec){ LIVE_SPEC=spec||{}; renderParams(liveImpl); }).catch(function(){});

  // ── COMPARE (bake-off): boot 2–4 subjects, drive one shared impairment, grid them.
  var cmpSel=new Set(["gosrt","srtgo"]), cmpToken=0, cmpDbc={};
  var CMP_CELLS={
    loss:{nm:"loss",p:[{k:"p",l:"loss",min:0,max:1,step:.01,f:"pct",c:"#ff4f57"}]},
    ge:{nm:"GE burst",p:[{k:"p",l:"→bad",min:0,max:.5,step:.01,f:"pct",c:"#ff8a3d"},{k:"r",l:"→good",min:.05,max:1,step:.05,f:"x",c:"#2fe08a"}]},
    delay:{nm:"delay",p:[{k:"baseMs",l:"base",min:0,max:500,step:5,f:"ms",c:"#3da5ff"},{k:"jitterMs",l:"jitter",min:0,max:200,step:5,f:"ms",c:"#3da5ff"}]},
    reorder:{nm:"reorder",p:[{k:"reorderPct",l:"pct",min:0,max:.3,step:.01,f:"pct",c:"#b07cff"},{k:"gapMs",l:"gap",min:0,max:80,step:5,f:"ms",c:"#b07cff"}]},
    corrupt:{nm:"corrupt",p:[{k:"pct",l:"pct",min:0,max:.05,step:.001,f:"pct",c:"#ffd23d"}]},
    ratelimit:{nm:"rate",p:[{k:"rateMbps",l:"Mbps",min:.5,max:20,step:.5,f:"mbps",c:"#2fe08a"}]}
  };
  var CMP_ORDER=["loss","ge","delay","reorder","corrupt","ratelimit"];
  function cmpFmt(pp,v){ if(pp.f==="pct"){var p=v*100;return (p>0&&p<10?p.toFixed(1):Math.round(p))+"%";} if(pp.f==="ms")return Math.round(v)+" ms"; if(pp.f==="mbps")return v+" Mbps"; if(pp.f==="x")return (+v).toFixed(2)+"×"; return String(v); }
  function cmpApi(u,o){ return fetch(u,o).then(function(r){return r.ok?(r.status===204?null:r.json()):Promise.reject(r);}); }
  function cmpEsc(s){ return (""+s).replace(/&/g,"&amp;").replace(/</g,"&lt;").replace(/"/g,"&quot;"); }
  function cmpHint(){ var n=cmpSel.size, el=document.getElementById("cmphint"); if(el) el.textContent = n<2 ? "pick at least 2 subjects" : n+" subjects · one shared impairment · "+(n>=4?"max reached":"up to "+(4-n)+" more"); }
  document.querySelectorAll(".cmpsub").forEach(function(b){
    b.classList.toggle("on", cmpSel.has(b.dataset.impl));
    b.addEventListener("click", function(){ var im=b.dataset.impl;
      if(cmpSel.has(im)) cmpSel.delete(im); else { if(cmpSel.size>=4) return; cmpSel.add(im); }
      b.classList.toggle("on", cmpSel.has(im)); cmpHint(); });
  });
  function cmpRenderImpair(list){
    var box=document.getElementById("cmpimpair"); if(!box) return;
    var h='<span class="cmpil">◉ Impair · all subjects</span><span class="cmppal">';
    CMP_ORDER.forEach(function(k){ h+='<button class="cmppalb" data-k="'+k+'">'+CMP_CELLS[k].nm+'</button>'; });
    h+='</span><span class="cmptox">';
    (list||[]).forEach(function(t){ var d=CMP_CELLS[t.kind]||{nm:t.kind,p:[]};
      d.p.forEach(function(pp){ var v=t.params[pp.k]; if(v==null)v=pp.min;
        h+='<span class="cmpk"><label>'+cmpEsc(d.nm)+' '+cmpEsc(pp.l)+'<b id="cv_'+t.id+pp.k+'">'+cmpFmt(pp,v)+'</b></label>'+
           '<input type=range data-t="'+t.id+'" data-k="'+pp.k+'" min="'+pp.min+'" max="'+pp.max+'" step="'+pp.step+'" value="'+v+'" style="accent-color:'+pp.c+'"><button class="cmprm" data-t="'+t.id+'" title="remove">✕</button></span>';
      });
    });
    h+='</span>'; box.innerHTML=h;
    box.querySelectorAll(".cmppalb").forEach(function(b){ b.onclick=function(){ cmpApi("/api/compare/toxics",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({kind:b.dataset.k})}).then(cmpLoadImpair); }; });
    box.querySelectorAll("input[type=range]").forEach(function(inp){ var tid=inp.dataset.t,k=inp.dataset.k,pp=null;
      (list||[]).forEach(function(t){ if(t.id===tid){ (CMP_CELLS[t.kind]||{p:[]}).p.forEach(function(x){ if(x.k===k)pp=x; }); } });
      inp.oninput=function(){ if(!pp)return; var nv=+inp.value; document.getElementById("cv_"+tid+k).textContent=cmpFmt(pp,nv);
        clearTimeout(cmpDbc[tid+k]); cmpDbc[tid+k]=setTimeout(function(){ var bb={}; bb[k]=nv; cmpApi("/api/compare/toxics/"+tid,{method:"PATCH",headers:{"Content-Type":"application/json"},body:JSON.stringify(bb)}); },80); };
    });
    box.querySelectorAll(".cmprm").forEach(function(b){ b.onclick=function(){ cmpApi("/api/compare/toxics/"+b.dataset.t,{method:"DELETE"}).then(cmpLoadImpair); }; });
  }
  function cmpLoadImpair(){ return cmpApi("/api/compare/toxics").then(cmpRenderImpair).catch(function(){}); }
  function cmpRenderGrid(subs){ var grid=document.getElementById("cmpgrid"); grid.className="cmpgrid n"+subs.length;
    grid.innerHTML=subs.map(function(s){ return '<div class="cmppane"><span class="cmplabel">'+cmpEsc(s.impl)+'</span><iframe src="'+cmpEsc(s.url)+'" allow="cross-origin-isolated; autoplay; fullscreen"></iframe></div>'; }).join(""); }
  function cmpRun(){ var impls=Array.from(cmpSel); if(impls.length<2){ cmpHint(); return; }
    var my=++cmpToken, grid=document.getElementById("cmpgrid"), qs="/api/compare/start?impls="+impls.join(",");
    grid.className="cmpgrid"; grid.innerHTML='<div class="cmpidle"><span class="ic spin">◐</span><h2>Arming '+impls.length+' subjects…</h2><p>Booting Prism + an impaired leg for each: '+cmpEsc(impls.join(", "))+' — a few seconds.</p></div>';
    (function poll(){ if(my!==cmpToken) return;
      cmpApi(qs,{method:"POST"}).then(function(s){ if(my!==cmpToken) return;
        if(s.subjects){ cmpRenderGrid(s.subjects); cmpLoadImpair(); }
        else if(s.error){ grid.innerHTML='<div class="cmpidle"><span class="ic err">⚠</span><h2 class="err">Bake-off unavailable</h2><p>'+cmpEsc(s.error)+'</p></div>'; }
        else setTimeout(poll,1000);
      }).catch(function(){ setTimeout(poll,1500); });
    })();
  }
  var cmpgo=document.getElementById("cmpgo"); if(cmpgo) cmpgo.addEventListener("click", cmpRun);
  cmpHint(); cmpLoadImpair();
})();
`
