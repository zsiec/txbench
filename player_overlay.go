package main

// playerOverlay is injected into Prism's player page: a floating impairment
// console (the same toxic sliders as -moqlive) that drives the downlink relay
// the player's WebTransport now flows through. Drag loss/delay up and the
// rendered WebCodecs frames freeze/tear and fall behind the audio, live.
const playerOverlay = `
<style>
  #tw-impair{position:fixed;top:14px;right:14px;z-index:99999;width:300px;
    font-family:ui-monospace,"SF Mono",Menlo,monospace;font-size:12px;color:#c6d6cb;
    background:rgba(8,11,14,.93);border:1px solid #1f9a60;box-shadow:0 0 28px -8px #2fe08a;backdrop-filter:blur(3px);}
  #tw-impair .h{display:flex;justify-content:space-between;align-items:center;padding:.5rem .65rem;border-bottom:1px solid #1a232c;
    background:repeating-linear-gradient(135deg,rgba(47,224,138,.06) 0 8px,transparent 8px 16px);}
  #tw-impair .h b{color:#2fe08a;letter-spacing:.18em;font-size:.62rem;text-transform:uppercase;}
  #tw-impair .h .x{cursor:pointer;color:#5f7268;}
  #tw-impair .b{padding:.6rem .65rem;max-height:70vh;overflow:auto;}
  #tw-impair .pal{display:flex;flex-wrap:wrap;gap:.3rem;margin-bottom:.55rem;}
  #tw-impair .pal button{font:inherit;font-size:.6rem;text-transform:uppercase;letter-spacing:.04em;color:#c6d6cb;
    background:#0c1014;border:1px solid #1a232c;padding:.3rem .45rem;cursor:pointer;}
  #tw-impair .pal button:hover{border-color:#1f9a60;color:#2fe08a;}
  #tw-impair .tox{border:1px solid #1a232c;margin-bottom:.45rem;background:#0c1014;}
  #tw-impair .tox .th{display:flex;justify-content:space-between;padding:.32rem .5rem;border-bottom:1px solid #1a232c;}
  #tw-impair .tox .th .nm{color:#e9f2ec;font-size:.66rem;}
  #tw-impair .tox .th .rm{cursor:pointer;color:#ff4f57;border:none;background:none;}
  #tw-impair .r{display:grid;grid-template-columns:70px 1fr 42px;gap:.35rem;align-items:center;margin:.22rem .5rem;}
  #tw-impair .r label{font-size:.58rem;color:#5f7268;}
  #tw-impair .r input{width:100%;accent-color:#2fe08a;}
  #tw-impair .r .v{font-size:.58rem;text-align:right;color:#e9f2ec;}
  #tw-impair .st{font-size:.58rem;color:#5f7268;margin-top:.4rem;letter-spacing:.05em;}
  #tw-impair .st b{color:#ff4f57;}
  #tw-impair .empty{color:#37463e;font-size:.62rem;font-style:italic;padding:.3rem 0;}
  #tw-impair.min .b{display:none;}
</style>
<div id="tw-impair">
  <div class="h"><b>◉ Impair · contribution</b><span class="x" onclick="document.getElementById('tw-impair').classList.toggle('min')">▣</span></div>
  <div class="b">
    <div class="pal" id="twpal"></div>
    <div id="twstack"></div>
    <div class="st" id="twst">relay clean · drag a cell to break the picture</div>
  </div>
</div>
<script>
(function(){
  var CELLS={loss:{nm:"loss",p:[{k:"p",l:"loss p",min:0,max:.3,step:.005}]},
    ge:{nm:"GE burst",p:[{k:"p",l:"p G→B",min:0,max:.3,step:.005},{k:"r",l:"r B→G",min:.05,max:1,step:.05}]},
    delay:{nm:"delay",p:[{k:"baseMs",l:"base ms",min:0,max:300,step:5},{k:"jitterMs",l:"jitter",min:0,max:120,step:5}]},
    reorder:{nm:"reorder",p:[{k:"reorderPct",l:"reorder",min:0,max:.2,step:.005},{k:"gapMs",l:"gap ms",min:0,max:60,step:5}]},
    corrupt:{nm:"corrupt",p:[{k:"pct",l:"corrupt",min:0,max:.02,step:.0005}]},
    ratelimit:{nm:"ratelimit",p:[{k:"rateMbps",l:"Mbps",min:.5,max:20,step:.5}]}};
  var ORDER=["loss","ge","delay","reorder","corrupt","ratelimit"],dbc={};
  function api(u,o){return fetch(u,o).then(function(r){return r.ok?(r.status===204?null:r.json()):Promise.reject(r);});}
  var pal=document.getElementById("twpal");
  ORDER.forEach(function(k){var b=document.createElement("button");b.textContent=CELLS[k].nm;
    b.onclick=function(){api("/impair/toxics",{method:"POST",body:JSON.stringify({kind:k})}).then(load);};pal.appendChild(b);});
  function fv(v){return (Math.abs(v)<1&&v!==0)?(+v).toFixed(4).replace(/0+$/,"").replace(/\.$/,""):String(v);}
  function load(){api("/impair/toxics").then(render);}
  function render(list){var h=document.getElementById("twstack");h.innerHTML="";
    if(!list.length){h.innerHTML='<div class="empty">no toxics — link is clean</div>';return;}
    list.forEach(function(t){var d=CELLS[t.kind]||{nm:t.kind,p:[]};var box=document.createElement("div");box.className="tox";
      box.innerHTML='<div class="th"><span class="nm">'+d.nm+' · '+t.id+'</span><button class="rm">✕</button></div>';
      box.querySelector(".rm").onclick=function(){api("/impair/toxics/"+t.id,{method:"DELETE"}).then(load);};
      d.p.forEach(function(pp){var v=t.params[pp.k];if(v==null)v=pp.min;var r=document.createElement("div");r.className="r";
        r.innerHTML='<label>'+pp.l+'</label><input type=range min="'+pp.min+'" max="'+pp.max+'" step="'+pp.step+'" value="'+v+'"><span class="v" id="pv_'+t.id+pp.k+'">'+fv(v)+'</span>';
        var inp=r.querySelector("input");inp.oninput=function(){document.getElementById("pv_"+t.id+pp.k).textContent=fv(+inp.value);
          clearTimeout(dbc[t.id+pp.k]);dbc[t.id+pp.k]=setTimeout(function(){var b={};b[pp.k]=+inp.value;
            api("/impair/toxics/"+t.id,{method:"PATCH",body:JSON.stringify(b)});},90);};
        box.appendChild(r);});
      h.appendChild(box);});}
  function poll(){api("/impair/stats").then(function(s){
    document.getElementById("twst").innerHTML=s.toxics+" toxic(s) · relay fwd "+s.relayForwarded+" · <b>drops "+s.relayDropped+"</b>";
  }).catch(function(){}).finally(function(){setTimeout(poll,800);});}
  load();poll();
})();
</script>
`
