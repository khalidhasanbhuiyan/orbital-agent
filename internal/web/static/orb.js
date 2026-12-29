// Orbital cute orb: slow gentle bounce/blink/smile (v7.15 user:
// no fast jumping — calm normal cute animation only).
// Idle 12fps, active 24fps, hidden paused, reduced-motion static.
// Activity cycle, no timers: look, blink, bounce+squash, wave, spin,
// sleep-Z, sparkles, hover happy, success check, error shake.
(function () {
  "use strict";
  class OrbitalOrb {
    constructor(canvas) {
      this.canvas = canvas; this.ctx = canvas.getContext("2d");
      this.state = "idle"; this.level = 0; this.smooth = 0;
      this.raf = null; this.last = 0; this.size = 40;
      this.hover = false; this.pulseKind = ""; this.pulseUntil = 0;
      this.born = performance.now();
      this.reduced = false; // v7.11 Windows animation-off must not kill cute orb
      const btn = canvas.parentElement;
      if (btn) {
        btn.addEventListener("pointerenter", () => { this.hover = true; this.wake(); });
        btn.addEventListener("pointerleave", () => { this.hover = false; this.wake(); });
      }
      // WebView2 reports hidden when unfocused/occluded though orb visible:
      // interval driver keeps 12fps regardless rAF throttling.
      this.lastFrame=0; this.timer=setInterval(()=>{const n=performance.now(); if(n-this.lastFrame>250){this.raf=null; this.tick(n);}},83); document.addEventListener('visibilitychange',()=>this.wake()); window.addEventListener('focus',()=>this.wake());
      this.resize(); this.wake();
    }
    resize() {
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const r = this.canvas.getBoundingClientRect();
      const css = Math.max(24, Math.round(r.width || 40));
      this.canvas.width = css * dpr; this.canvas.height = css * dpr;
      this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0); this.size = css;
      this.wake();
    }
    setState(s) { s = s || "idle"; if (s !== this.state) { this.state = s; this.wake(); } }
    pulse(kind) { this.pulseKind = kind; this.pulseUntil = performance.now() + 1400; this.wake(); }
    setAudioLevel(v) {
      v = Math.max(0, Math.min(1, Number(v) || 0));
      if (Math.abs(v - this.level) > 0.04) { this.level = v; this.wake(); } else this.level = v;
    }
    fps() {
      if (this.reduced) return 0;
      return (this.state === "idle" || this.state === "paused") && !this.hover ? 12 : 24;
    }
    wake() {
      if (this.stopped || this.raf) return;
      this.raf = requestAnimationFrame((ts) => this.tick(ts));
    }
    tick(ts) {
      this.raf = null;
      const fps = this.fps();
      if (!fps) { this.render(ts); return; }
      if (this.last && ts - this.last < 1000 / fps - 2) { this.wake(); return; }
      this.last = ts; this.lastFrame = ts; this.render(ts);
      this.wake();
    }
    stop() { this.stopped=true; if (this.raf) cancelAnimationFrame(this.raf); this.raf=null; if(this.timer){clearInterval(this.timer);this.timer=null;} }
    palette() {
      switch (this.state) {
        case "listening": return ["#5ff2df", "#38bdf8", "rgba(94,244,224,.8)"];
        case "thinking": return ["#fcd34d", "#38bdf8", "rgba(251,191,36,.75)"];
        case "acting": case "live": return ["#6ee7b7", "#22d3ee", "rgba(52,211,153,.8)"];
        case "speaking": return ["#bae6fd", "#2dd4bf", "rgba(186,230,253,.85)"];
        case "paused": return ["#fbbf24", "#fb7185", "rgba(251,191,36,.5)"];
        case "waiting": return ["#fbbf24", "#f59e0b", "rgba(251,191,36,.8)"];
        case "verifying": return ["#a78bfa", "#38bdf8", "rgba(167,139,250,.8)"];
        case "blocked": return ["#fb7185", "#f43f5e", "rgba(251,113,133,.7)"];
        default: return ["#5eead4", "#0ea5e9", "rgba(165,243,252,.55)"];
      }
    }
    render(now) {
      const ctx = this.ctx, s = this.size, t = (now - this.born) / 1000;
      const pulse = now < this.pulseUntil ? this.pulseKind : "";
      const idle = this.state === "idle" || this.state === "paused";
      const cyc = idle && !this.reduced ? t % 28 : -1;
      const waving = cyc >= 8 && cyc < 10.5;
      const spinning = false; // no spin: gentle sway only
      const sleeping = cyc >= 21 && cyc < 26;
      const lookX = this.hover ? 0 :
        cyc >= 2 && cyc < 6 ? Math.sin((cyc - 2) / 4 * Math.PI) * 0.7 :
        this.state === "listening" ? Math.sin(t * 0.9) * 0.4 : Math.sin(t * 0.35) * 0.25;
      const lookY = sleeping ? 0.5 : Math.cos(t * 0.45) * 0.15;
      const blink = sleeping || (t % 4.6) > 4.44; // slow calm blink
      const target = this.state === "speaking" ? 0.45 + 0.22 * Math.sin(t * 4) :
        this.state === "acting" ? 0.35 : this.level;
      this.smooth += (target - this.smooth) * 0.25;
      ctx.clearRect(0, 0, s, s);
      const cx = s / 2, cy = s / 2;
      const bounce = idle && !sleeping ? (Math.sin(t * 0.9) + 1) / 2 : 0; // gentle ~7s sway
      const squash = idle ? Math.sin(t * 1.8) * 0.012 : Math.sin(t * 2.4) * 0.008;
      const shake = pulse === "error" ? Math.sin(t * 18) * s * 0.02 : 0;
      const spin = Math.sin(t * 0.45) * 0.04; // tiny gentle tilt, never a spin
      const R = s * (0.335 + this.smooth * 0.035 + (this.hover ? 0.02 : 0));
      const pal = this.palette();
      let g = ctx.createRadialGradient(cx, cy, R * 0.4, cx, cy, s * 0.5);
      g.addColorStop(0, pal[2].replace(/[\d.]+\)$/, "0.28)"));
      g.addColorStop(1, "rgba(0,0,0,0)");
      ctx.fillStyle = g; ctx.beginPath(); ctx.arc(cx, cy, s * 0.5, 0, 7); ctx.fill();
      // orbit ring + satellite
      ctx.save(); ctx.translate(cx + shake, cy - bounce * s * 0.02);
      ctx.rotate(-0.32); ctx.scale(1, 0.38);
      ctx.beginPath(); ctx.arc(0, 0, R * 1.28, 0.3, Math.PI * 1.75);
      ctx.strokeStyle = pal[2]; ctx.lineWidth = Math.max(1, s * 0.028); ctx.lineCap = "round"; ctx.stroke();
      const sa = t * (this.state === "thinking" || this.state === "acting" ? 1.2 : 0.55);
      ctx.fillStyle = "#fff"; ctx.beginPath();
      ctx.arc(Math.cos(sa) * R * 1.28, Math.sin(sa) * R * 1.28, Math.max(1.3, s * 0.045), 0, 7); ctx.fill();
      ctx.restore();
      // sparkles
      if (!sleeping) for (let i = 0; i < 3; i++) {
        const a = t * 0.4 + i * 2.1, tw = 0.5 + 0.5 * Math.sin(t * 1.2 + i * 2);
        const x = cx + Math.cos(a) * R * 1.32, y = cy + Math.sin(a) * R * 1.05 - s * 0.04;
        ctx.fillStyle = "rgba(255,255,255," + (0.25 + tw * 0.65).toFixed(2) + ")";
        const r = s * 0.028 * (0.6 + tw * 0.7);
        ctx.beginPath();
        ctx.moveTo(x, y - r * 2); ctx.lineTo(x + r * 0.7, y - r * 0.7); ctx.lineTo(x + r * 2, y);
        ctx.lineTo(x + r * 0.7, y + r * 0.7); ctx.lineTo(x, y + r * 2); ctx.lineTo(x - r * 0.7, y + r * 0.7);
        ctx.lineTo(x - r * 2, y); ctx.lineTo(x - r * 0.7, y - r * 0.7); ctx.closePath(); ctx.fill();
      }
      // body
      ctx.save();
      ctx.translate(cx + shake, cy - bounce * s * 0.012); // ~0.5px soft bob
      ctx.rotate(spin); ctx.scale(1 + squash, 1 - squash);
      g = ctx.createRadialGradient(-R * 0.35, -R * 0.4, R * 0.15, 0, 0, R * 1.25);
      g.addColorStop(0, "#f0fffe"); g.addColorStop(0.32, pal[0]);
      g.addColorStop(0.78, pal[1]); g.addColorStop(1, "#075985");
      ctx.fillStyle = g; ctx.beginPath(); ctx.arc(0, 0, R, 0, 7); ctx.fill();
      g = ctx.createRadialGradient(-R * 0.38, -R * 0.45, 1, -R * 0.3, -R * 0.35, R * 0.55);
      g.addColorStop(0, "rgba(255,255,255,.75)"); g.addColorStop(1, "rgba(255,255,255,0)");
      ctx.fillStyle = g; ctx.beginPath(); ctx.arc(-R * 0.3, -R * 0.35, R * 0.55, 0, 7); ctx.fill();
      // waving arm
      if (waving || this.hover) {
        const wa = Math.sin(t * 3.2) * 0.35; // slow friendly wave
        const hx = R * (1.18 + Math.sin(wa) * 0.18), hy = -R * (0.62 + Math.cos(wa) * 0.12);
        ctx.strokeStyle = pal[1]; ctx.lineWidth = R * 0.24; ctx.lineCap = "round";
        ctx.beginPath(); ctx.moveTo(R * 0.82, R * 0.25);
        ctx.quadraticCurveTo(R * 1.25, -R * 0.1, hx, hy); ctx.stroke();
        ctx.fillStyle = pal[0]; ctx.beginPath(); ctx.arc(hx, hy, R * 0.17, 0, 7); ctx.fill();
      }
      // BIG face, readable at 40px
      const ex = R * 0.36, ey = -R * 0.08, lx = lookX * R * 0.14, ly = lookY * R * 0.1;
      ctx.fillStyle = "rgba(8,32,42,.92)";
      for (const dx of [-ex, ex]) {
        ctx.beginPath();
        if (blink) ctx.ellipse(dx + lx, ey + ly, R * 0.14, R * 0.035, 0, 0, 7);
        else if (this.hover || pulse === "success")
          ctx.ellipse(dx + lx, ey + ly, R * 0.15, R * 0.07, 0, Math.PI, 7);
        else ctx.ellipse(dx + lx, ey + ly, R * 0.13, R * 0.19, 0, 0, 7);
        ctx.fill();
        if (!blink && !this.hover) {
          ctx.fillStyle = "#fff"; ctx.beginPath();
          ctx.arc(dx + lx + R * 0.045, ey + ly - R * 0.07, R * 0.045, 0, 7); ctx.fill();
          ctx.fillStyle = "rgba(8,32,42,.92)";
        }
      }
      ctx.strokeStyle = "rgba(8,32,42,.85)"; ctx.lineWidth = Math.max(1.2, R * 0.09); ctx.lineCap = "round";
      ctx.beginPath();
      if (pulse === "error") ctx.arc(lx, R * 0.52, R * 0.16, Math.PI * 1.15, Math.PI * 1.85);
      else if (this.state === "listening" || this.state === "speaking") {
        ctx.fillStyle = "rgba(8,32,42,.85)";
        ctx.ellipse(lx, R * 0.34, R * 0.13, R * (0.1 + this.smooth * 0.14), 0, 0, 7); ctx.fill();
      } else ctx.arc(lx, R * 0.14, R * ((this.hover ? 0.34 : 0.27) + Math.sin(t * 0.9) * 0.015), Math.PI * 0.18, Math.PI * 0.82); // soft smile
      ctx.stroke();
      ctx.fillStyle = "rgba(251,150,180," + (this.hover ? 0.65 : 0.45) + ")";
      for (const dx of [-R * 0.58, R * 0.58]) {
        ctx.beginPath(); ctx.ellipse(dx, R * 0.3, R * 0.2, R * 0.11, 0, 0, 7); ctx.fill();
      }
      ctx.restore();
      if (this.state === "listening") for (let i = 0; i < 3; i++) {
        const p = ((t * 0.45 + i / 3) % 1);
        ctx.beginPath(); ctx.arc(cx, cy, R * (1.15 + p * 0.5), 0, 7);
        ctx.strokeStyle = "rgba(94,244,224," + ((1 - p) * 0.55).toFixed(2) + ")";
        ctx.lineWidth = Math.max(1, s * 0.025); ctx.stroke();
      }
      if (pulse === "success") {
        const bx = cx + R * 0.95, by = cy - R * 0.95, br = s * 0.14;
        ctx.fillStyle = "#22c55e"; ctx.beginPath(); ctx.arc(bx, by, br, 0, 7); ctx.fill();
        ctx.strokeStyle = "#fff"; ctx.lineWidth = br * 0.32; ctx.lineCap = "round"; ctx.lineJoin = "round";
        ctx.beginPath(); ctx.moveTo(bx - br * 0.45, by); ctx.lineTo(bx - br * 0.12, by + br * 0.38);
        ctx.lineTo(bx + br * 0.5, by - br * 0.4); ctx.stroke();
      }
      if (sleeping) {
        ctx.fillStyle = "rgba(186,230,253,.95)"; ctx.textAlign = "center";
        for (let i = 0; i < 3; i++) {
          const p = ((t * 0.3 + i / 3) % 1);
          ctx.globalAlpha = 1 - p;
          ctx.font = "700 " + Math.round(s * (0.16 + p * 0.14)) + "px Segoe UI,sans-serif";
          ctx.fillText("Z", cx + R * 0.8 + p * s * 0.14, cy - R * 0.7 - p * s * 0.22);
        }
        ctx.globalAlpha = 1;
      }
    }
  }
  window.OrbitalOrb = OrbitalOrb;
})();
