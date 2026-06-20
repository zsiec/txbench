package main

// liveHTML is the self-contained Live Control console served by -live: a
// Toxiproxy-style stack of runtime-mutable impairment "toxics" with sliders, a
// live monitor (delivery / retransmits / goodput) of the real gosrt stream
// flowing through the swappable relay, and snapshot-to-scenario. Signal Bench
// aesthetic, matching the composer and dashboard.
const liveHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Transit-WPT · Live Control</title>
<style>
  :root {
    --bg:#06080a; --panel:#0c1014; --panel2:#10151b; --line:#1a232c;
    --ink:#c6d6cb; --ink2:#e9f2ec; --muted:#5f7268; --faint:#37463e;
    --phos:#2fe08a; --phos-dim:#1f9a60; --amber:#f1a52f; --red:#ff4f57; --cyan:#36cfe0; --blue:#5e7bd6;
    --mono:ui-monospace,"SF Mono","JetBrains Mono","Cascadia Code","Source Code Pro",Menlo,Consolas,monospace;
  }
  * { box-sizing:border-box; }
  html,body { margin:0; }
  body { background:radial-gradient(120% 80% at 50% -10%, rgba(241,165,47,.05), transparent 60%), var(--bg);
    color:var(--ink); font-family:var(--mono); font-size:13px; line-height:1.5; -webkit-font-smoothing:antialiased; letter-spacing:.01em; padding:2rem 1.6rem 4rem; }
  body::before { content:""; position:fixed; inset:0; pointer-events:none; z-index:9999; opacity:.5;
    background:repeating-linear-gradient(0deg, transparent 0 2px, rgba(0,0,0,.18) 3px, transparent 4px); mix-blend-mode:multiply; }
  .wrap { max-width:1320px; margin:0 auto; }
  .mast { display:flex; align-items:baseline; gap:1rem; flex-wrap:wrap; border-bottom:1px solid var(--line); padding-bottom:1rem; margin-bottom:1.3rem; }
  .kicker { font-size:.62rem; letter-spacing:.4em; color:var(--cyan); text-transform:uppercase; }
  .title { font-size:1.9rem; font-weight:700; letter-spacing:.02em; color:var(--ink2); text-shadow:0 0 16px rgba(241,165,47,.28); margin:0; }
  .title b { color:var(--amber); }
  .warn { margin-left:auto; font-size:.6rem; letter-spacing:.14em; color:var(--amber); border:1px solid #4a3a16; background:rgba(241,165,47,.06); padding:.3rem .6rem; text-transform:uppercase; }
  .warn::before { content:"●"; margin-right:.4em; animation:blink 1.6s steps(1) infinite; }
  @keyframes blink { 0%,60%{opacity:1} 61%,100%{opacity:.3} }

  .cols { display:grid; grid-template-columns:minmax(0,440px) minmax(0,1fr); gap:1.4rem; align-items:start; }
  @media (max-width:900px){ .cols{ grid-template-columns:1fr; } }
  .pane { border:1px solid var(--line); background:linear-gradient(180deg,var(--panel2),var(--panel)); }
  .pane > h2 { margin:0; font-size:.66rem; letter-spacing:.24em; color:var(--cyan); text-transform:uppercase; padding:.7rem .9rem; border-bottom:1px solid var(--line);
    background:repeating-linear-gradient(135deg, rgba(54,207,224,.03) 0 8px, transparent 8px 16px); display:flex; align-items:center; gap:.5rem; }
  .pane > h2 .rt { margin-left:auto; color:var(--muted); font-size:.6rem; letter-spacing:.1em; text-transform:none; }
  .body { padding:.9rem; }

  .palette { display:flex; flex-wrap:wrap; gap:.4rem; margin-bottom:.9rem; }
  .chip { cursor:pointer; font-size:.6rem; letter-spacing:.1em; text-transform:uppercase; padding:.32rem .55rem; border:1px solid var(--line); color:var(--ink); background:#070a0d; transition:.12s; }
  .chip:hover { border-color:var(--amber); color:var(--amber); box-shadow:0 0 14px -7px var(--amber); transform:translateY(-1px); }
  .chip .plus { color:var(--amber); margin-right:.25em; }

  .toxics { display:flex; flex-direction:column; gap:.7rem; }
  .empty { color:var(--faint); font-size:.74rem; text-align:center; padding:1.4rem .5rem; line-height:1.7; border:1px dashed var(--line); }
  .empty b { color:var(--phos); }
  .tox { border:1px solid var(--line); background:#080b0e; }
  .tox-head { display:flex; align-items:center; gap:.5rem; padding:.5rem .65rem; border-bottom:1px solid var(--line); background:#0b0f13; }
  .tox-head .id { font-size:.58rem; color:var(--faint); letter-spacing:.1em; }
  .tox-head .nm { font-size:.66rem; letter-spacing:.16em; color:var(--amber); text-transform:uppercase; font-weight:700; }
  .tox-head .rm { margin-left:auto; cursor:pointer; background:transparent; border:1px solid var(--line); color:var(--muted); font-size:.7rem; padding:.05rem .45rem; }
  .tox-head .rm:hover { color:var(--red); border-color:var(--red); }
  .sliders { padding:.6rem .7rem; display:flex; flex-direction:column; gap:.55rem; }
  .sl { display:grid; grid-template-columns:82px 1fr 54px; gap:.6rem; align-items:center; }
  .sl label { font-size:.62rem; color:var(--muted); letter-spacing:.04em; }
  .sl .val { font-size:.72rem; color:var(--ink2); text-align:right; font-variant-numeric:tabular-nums; }
  input[type=range] { -webkit-appearance:none; appearance:none; height:3px; background:var(--line); outline:none; }
  input[type=range]::-webkit-slider-thumb { -webkit-appearance:none; width:13px; height:13px; border-radius:50%; background:var(--amber); box-shadow:0 0 10px -1px var(--amber); cursor:pointer; }
  input[type=range]::-moz-range-thumb { width:13px; height:13px; border:none; border-radius:50%; background:var(--amber); box-shadow:0 0 10px -1px var(--amber); cursor:pointer; }

  .leds { display:grid; grid-template-columns:repeat(auto-fit,minmax(92px,1fr)); gap:1px; background:var(--line); border:1px solid var(--line); margin-bottom:1rem; }
  .led { background:var(--panel); padding:.6rem .65rem; position:relative; }
  .led::after { content:""; position:absolute; left:0; top:0; bottom:0; width:2px; background:var(--c,var(--phos)); box-shadow:0 0 8px var(--c,var(--phos)); }
  .led .k { font-size:.52rem; letter-spacing:.14em; color:var(--muted); text-transform:uppercase; }
  .led .v { font-size:1.45rem; font-weight:700; color:var(--ink2); font-variant-numeric:tabular-nums; line-height:1.2; }
  .led .v small { font-size:.62rem; color:var(--muted); }
  .led .v.lit { color:var(--c); text-shadow:0 0 12px var(--c); }

  .chart-h { display:flex; justify-content:space-between; font-size:.56rem; letter-spacing:.2em; color:var(--faint); text-transform:uppercase; margin:.3rem 0 .35rem; }
  .chart-h .leg b { font-weight:400; }
  .chart-h .leg .g { color:var(--phos); } .chart-h .leg .a { color:var(--amber); }
  canvas { width:100%; height:150px; display:block; background:linear-gradient(180deg,#070a0d,#0a0e12); border:1px solid var(--line); }
  .axis { display:flex; justify-content:space-between; font-size:.54rem; color:var(--faint); margin-top:.25rem; }

  .snap { margin-top:1.2rem; }
  .snap .bar { display:flex; gap:.5rem; align-items:center; margin-bottom:.5rem; }
  .btn { cursor:pointer; font-size:.62rem; letter-spacing:.12em; text-transform:uppercase; padding:.4rem .7rem; border:1px solid var(--line); background:#070a0d; color:var(--ink); transition:.12s; }
  .btn:hover { border-color:var(--phos-dim); color:var(--phos); }
  .btn.primary { color:var(--phos); border-color:var(--phos-dim); }
  .snap .msg { margin-left:auto; font-size:.6rem; color:var(--phos); opacity:0; transition:.2s; letter-spacing:.1em; }
  .snap .msg.show { opacity:1; }
  .snap textarea { width:100%; height:150px; resize:vertical; font-family:var(--mono); font-size:.72rem; background:#070a0d; color:var(--ink2); border:1px solid var(--line); padding:.5rem; white-space:pre; }
  .hint { color:var(--faint); font-size:.66rem; line-height:1.6; margin-top:.4rem; }
  .hint b { color:var(--muted); }
</style>
</head>
<body>
<div class="wrap">
  <header class="mast">
    <div>
      <div class="kicker">Impair · Transit-WPT</div>
      <h1 class="title">LIVE·<b>CONTROL</b></h1>
    </div>
    <div class="warn">live · not bit-deterministic · snapshot to reproduce</div>
  </header>

  <div class="cols">
    <div class="pane">
      <h2>Toxic stack <span class="rt" id="stack-rt"></span></h2>
      <div class="body">
        <div class="palette" id="palette"></div>
        <div class="toxics" id="toxics"></div>
      </div>
    </div>

    <div class="pane">
      <h2>Live monitor — real gosrt through the swappable relay <span class="rt" id="mon-rt">● connecting</span></h2>
      <div class="body">
        <div class="leds" id="leds"></div>
        <div class="chart-h"><span>~60s window</span><span class="leg"><b class="g">━ delivery %</b> &nbsp; <b class="a">▮ retransmits/s</b></span></div>
        <canvas id="chart" width="900" height="300"></canvas>
        <div class="axis"><span>−60s</span><span>now</span></div>

        <div class="snap">
          <div class="bar"><button class="btn primary" id="b-snap">Snapshot ▸ scenario</button><button class="btn" id="b-copy">Copy</button><button class="btn" id="b-dl">Download</button><span class="msg" id="snap-msg"></span></div>
          <textarea id="snap-json" spellcheck="false" placeholder="POST /api/snapshot crystallizes the live toxic stack into a deterministic, replayable scenario — the bridge from play to commit."></textarea>
          <div class="hint">Drag a slider and watch delivery hold while retransmits climb (ARQ recovering) — then push loss past the latency budget and watch delivery fall. The snapshot is a normal scenario: feed it to <b>-transit</b> or the composer to reproduce deterministically.</div>
        </div>
      </div>
    </div>
  </div>
</div>

<script>
(function(){
  "use strict";
  var CELLS = {
    loss:{nm:"Bernoulli loss", p:[{k:"p",l:"loss p",min:0,max:0.3,step:0.005}]},
    ge:{nm:"Gilbert-Elliott", p:[{k:"p",l:"p · G→B",min:0,max:0.2,step:0.005},{k:"r",l:"r · B→G",min:0,max:1,step:0.02},{k:"h",l:"good-keep",min:0,max:1,step:0.02},{k:"k",l:"bad-keep",min:0,max:1,step:0.02}]},
    delay:{nm:"Delay + jitter", p:[{k:"baseMs",l:"base ms",min:0,max:400,step:5},{k:"jitterMs",l:"jitter ms",min:0,max:100,step:1}]},
    reorder:{nm:"Reorder + dup", p:[{k:"reorderPct",l:"reorder",min:0,max:0.3,step:0.005},{k:"gapMs",l:"gap ms",min:0,max:50,step:1},{k:"dupPct",l:"dup",min:0,max:0.1,step:0.002}]},
    corrupt:{nm:"Corrupt", p:[{k:"pct",l:"corrupt",min:0,max:0.05,step:0.0005}]},
    ratelimit:{nm:"Rate limit", p:[{k:"rateMbps",l:"Mbps",min:0.5,max:50,step:0.5},{k:"queueBytes",l:"queue B",min:4000,max:256000,step:4000}]}
  };
  var ORDER=["loss","ge","delay","reorder","corrupt","ratelimit"];
  var $=function(id){return document.getElementById(id);};
  function fmt(n){ return (n===Math.round(n))?String(n):String(Math.round(n*1000)/1000); }

  var palette=$("palette");
  ORDER.forEach(function(t){ var b=document.createElement("button"); b.className="chip"; b.innerHTML='<span class="plus">+</span>'+t;
    b.onclick=function(){ fetch("/api/toxics",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({kind:t})}).then(loadStack); }; palette.appendChild(b); });

  function loadStack(){ return fetch("/api/toxics").then(function(r){return r.json();}).then(renderStack); }
  function renderStack(list){
    list=list||[]; $("stack-rt").textContent=list.length+" toxic"+(list.length===1?"":"s")+" active";
    var host=$("toxics"); host.innerHTML="";
    if(!list.length){ host.innerHTML='<div class="empty">clean passthrough — <b>no impairment</b>.<br>add a toxic above to impair the live stream.</div>'; return; }
    list.forEach(function(tx){
      var c=CELLS[tx.kind]; if(!c) return; var el=document.createElement("div"); el.className="tox";
      var h='<div class="tox-head"><span class="id">'+tx.id+'</span><span class="nm">'+c.nm+'</span><button class="rm" data-id="'+tx.id+'">✕ remove</button></div><div class="sliders">';
      c.p.forEach(function(f){ var v=tx.params[f.k]!=null?tx.params[f.k]:f.min;
        h+='<div class="sl"><label>'+f.l+'</label><input type="range" min="'+f.min+'" max="'+f.max+'" step="'+f.step+'" value="'+v+'" data-id="'+tx.id+'" data-k="'+f.k+'"><span class="val" id="v_'+tx.id+'_'+f.k+'">'+fmt(v)+'</span></div>'; });
      h+='</div>'; el.innerHTML=h;
      el.querySelector(".rm").onclick=function(){ fetch("/api/toxics/"+tx.id,{method:"DELETE"}).then(loadStack); };
      el.querySelectorAll("input[type=range]").forEach(function(s){ s.oninput=function(){
        var id=s.dataset.id, k=s.dataset.k, val=Number(s.value);
        $("v_"+id+"_"+k).textContent=fmt(val); patch(id,k,val);
      }; });
      host.appendChild(el);
    });
  }
  var ptmr={};
  function patch(id,k,val){ clearTimeout(ptmr[id+k]); ptmr[id+k]=setTimeout(function(){ var b={}; b[k]=val;
    fetch("/api/toxics/"+id,{method:"PATCH",headers:{"Content-Type":"application/json"},body:JSON.stringify(b)}); }, 90); }

  // ── live monitor ──
  function led(host,k,v,unit,c,lit){ var e=document.createElement("div"); e.className="led"; if(c)e.style.setProperty("--c",c);
    e.innerHTML='<div class="k">'+k+'</div><div class="v'+(lit?' lit':'')+'">'+v+(unit?'<small> '+unit+'</small>':'')+'</div>'; host.appendChild(e); }
  var series=[];
  function poll(){
    fetch("/api/stats").then(function(r){return r.json();}).then(function(d){
      $("mon-rt").textContent="● live · "+d.sent+" sent";
      series=d.series||[];
      var L=$("leds"); L.innerHTML="";
      var dp=d.deliveryPct;
      led(L,"delivery", fmt(dp), "%", dp>=99?"var(--phos)":(dp>=90?"var(--amber)":"var(--red)"), true);
      led(L,"goodput", fmt(d.goodputMbps), "Mb/s", "var(--cyan)");
      led(L,"relay drops", d.relayDropped, "", d.relayDropped>0?"var(--red)":"var(--phos)");
      led(L,"retransmits", d.retransmits, "", "var(--amber)", d.retransmits>0);
      led(L,"NAKs", d.naks, "", "var(--amber)");
      led(L,"RTT", fmt(d.rttMs), "ms", "var(--cyan)");
      draw();
    }).catch(function(){ $("mon-rt").textContent="● reconnecting"; });
  }
  function draw(){
    var cv=$("chart"), ctx=cv.getContext("2d"), W=cv.width, H=cv.height, n=series.length;
    ctx.clearRect(0,0,W,H);
    ctx.strokeStyle="rgba(26,35,44,.8)"; ctx.lineWidth=1;
    for(var g=0;g<=4;g++){ var y=H*g/4+.5; ctx.beginPath(); ctx.moveTo(0,y); ctx.lineTo(W,y); ctx.stroke(); }
    if(n<2) return;
    var step=W/(n-1);
    var maxr=1, i;
    for(i=1;i<n;i++){ var dd=series[i].retransmits-series[i-1].retransmits; if(dd>maxr)maxr=dd; }
    ctx.fillStyle="rgba(241,165,47,.5)";
    for(i=1;i<n;i++){ var d=Math.max(series[i].retransmits-series[i-1].retransmits,0); var bh=H*0.9*d/maxr;
      ctx.fillRect((i-1)*step, H-bh, Math.max(step-1,1), bh); }
    ctx.strokeStyle="#2fe08a"; ctx.lineWidth=2; ctx.shadowColor="rgba(47,224,138,.6)"; ctx.shadowBlur=6;
    ctx.beginPath();
    for(i=0;i<n;i++){ var x=i*step, y=H-(H*0.96*series[i].deliveryPct/100)-2; if(i===0)ctx.moveTo(x,y); else ctx.lineTo(x,y); }
    ctx.stroke(); ctx.shadowBlur=0;
  }

  // ── snapshot ──
  function flash(t){ var m=$("snap-msg"); m.textContent=t; m.classList.add("show"); setTimeout(function(){m.classList.remove("show");},1400); }
  $("b-snap").onclick=function(){ fetch("/api/snapshot",{method:"POST"}).then(function(r){return r.text();}).then(function(t){ $("snap-json").value=t; flash("captured"); }); };
  $("b-copy").onclick=function(){ navigator.clipboard.writeText($("snap-json").value).then(function(){flash("copied");}); };
  $("b-dl").onclick=function(){ var blob=new Blob([$("snap-json").value||"{}"],{type:"application/json"}); var a=document.createElement("a"); a.href=URL.createObjectURL(blob); a.download="live-snapshot.json"; a.click(); flash("downloaded"); };

  loadStack();
  poll(); setInterval(poll, 700);
})();
</script>
</body>
</html>
`
