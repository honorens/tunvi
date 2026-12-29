// The moving tunnel behind the page: the same geometry and light as in the app
// (internal/gui/tunnel.go and tunnel_bake.go), computed per pixel on the GPU.
(() => {
  "use strict";

  const vertex = "attribute vec2 at; void main() { gl_Position = vec4(at, 0., 1.); }";
  const fragment = `
    precision highp float;
    uniform vec2 size, center, scale;  // pixels; scale is a cross section with radius 1
    uniform float travel, pale;        // pale is 1 in the light theme
    uniform vec3 tint;

    const float eye = 1.7, nearest = .45, road = .6, gap = 2., lamp = 1.15;
    const vec3 asphalt = vec3(8., 14., 23.) / 255.;

    vec3 linear(vec3 c) { return mix(c / 12.92, pow((c + .055) / 1.055, vec3(2.4)), step(.04045, c)); }
    vec3 display(vec3 c) { return mix(c * 12.92, 1.055 * pow(c, vec3(1. / 2.4)) - .055, step(.0031308, c)); }
    float falloff(float x) { return 1. / (1. + x * x); }
    float coverage(float inside, float unit) { return clamp(inside * unit + .5, 0., 1.); }

    float hash(vec2 p) {
      vec3 q = fract(vec3(p.xyx) * .1031);
      q += dot(q, q.yzx + 33.33);
      return fract((q.x + q.y) * q.z) - .5;
    }
    float grain(vec2 p) {
      p = p * 256. + 4096.;
      vec2 i = floor(p), f = fract(p);
      return mix(mix(hash(i), hash(i + vec2(1., 0.)), f.x), mix(hash(i + vec2(0., 1.)), hash(i + 1.), f.x), f.y);
    }

    // A stripe along the tunnel. Returns its coverage and the radius it lies on.
    vec2 beam(vec2 p, vec2 at, vec2 side) {
      float turn = at.x * side.y - at.y * side.x;
      float radius = (p.x * side.y - p.y * side.x) / turn;
      if (radius <= .02) return vec2(0.);
      float width = abs(turn) * scale.x * scale.y / length(at * scale);
      float across = abs(p.x * at.y - p.y * at.x) / abs(turn);
      return vec2(clamp((radius - across) * width + .5, 0., min(1., 2. * radius * width)), radius);
    }

    // rgb is light on the wall; a is how much of the lamp color it blocks.
    vec4 over(vec4 p, vec3 c, float a) { return mix(p, vec4(c, 1.), a); }
    vec4 shine(vec4 p, float a) { return p * (1. - a); }

    vec4 wall(vec2 q, bool lit) {
      vec2 p = vec2(abs(q.x), q.y);
      float r = max(.001, length(p)), noise = grain(q), lum;
      if (p.y > .75 * p.x) {
        float u = road * p.x / p.y;
        lum = .14 + .32 * falloff((u - .58) * 12.) + .16 * falloff((u - .75) * 65.) + .055 * noise;
      } else {
        float v = p.y / r;
        lum = .24 + .25 * falloff((v + .55) * 5.) + .24 * falloff((v - .23) * 9.) +
          .32 * falloff((v + .866) * 19.) + .025 * noise;
        for (int i = 0; i < 6; i++) {
          float seam = i == 0 ? -.973 : i == 1 ? -.76 : i == 2 ? -.27 : i == 3 ? .04 : i == 4 ? .39 : .55;
          float d = abs(v - seam);
          if (d < .1) lum += .08 * falloff((v - seam - .006) * 310.) - .14 * falloff(d * 420.);
        }
      }
      lum += .3 * falloff(3. * r) - .12 * r * r;
      lum = clamp(mix(lum, .46 + .54 * lum, pale), 0., 1.);
      vec3 base = mix(vec3(6., 11., 19.), vec3(133., 152., 173.), pale) / 255.;
      vec3 steel = mix(vec3(62., 80., 103.), vec3(249., 252., 255.), pale) / 255.;
      vec3 ink = linear(mix(vec3(246., 248., 252.), vec3(16., 29., 47.), pale) / 255.), dark = linear(asphalt);
      vec4 c = vec4(linear(mix(base, steel, lum)), 1.);
      vec2 b;
      if (p.y < 0.) {
        vec2 at = vec2(.5, -.866);
        c = over(c, dark, beam(p, at, vec2(.055, .032)).x * .392);
        if (!lit) return c;
        for (int i = 4; i > 0; i--) {
          float n = float(i), glow = n * n * .01;
          b = beam(p, at, vec2(glow, glow * .58));
          c = shine(c, b.x * .157 / n * min(1., b.y * 1.3));
        }
        b = beam(p, at, vec2(.026, .015));
        return over(shine(c, b.x), vec3(1.), b.x * .47);
      }
      c = over(c, dark, beam(p, vec2(.98, .2), vec2(-.009, .04)).x * .47);
      c = over(c, dark, beam(p, vec2(.8, road), vec2(.055, -.036)).x * .647);
      c = shine(c, beam(p, vec2(.8, road), vec2(.008, -.006)).x * .725);
      c = over(c, ink, beam(p, vec2(.68, road), vec2(.009, 0.)).x * .412);
      if (!lit) return c;
      b = beam(p, vec2(0., road), vec2(.015, 0.));
      c = over(c, ink, b.x * .569 * min(1., b.y * 1.3));
      b = beam(p, vec2(.57, road), vec2(.04, 0.));
      c = shine(c, b.x * .063 * min(1., b.y * 1.3));
      for (int i = 4; i > 0; i--) {
        float n = float(i), glow = n * n * .01;
        b = beam(p, vec2(.98, .2), vec2(-glow * .21, glow));
        c = shine(c, b.x * .11 / n * min(1., b.y * 1.3));
      }
      return shine(c, beam(p, vec2(.98, .2), vec2(-.003, .013)).x);
    }

    // Lamps travel towards the camera, and light their part of the wall. It is
    // cut off across the tunnel, but never along the edges of the glow.
    bool lamps(vec2 p) {
      p.x = abs(p.x);
      for (int i = 0; i < 10; i++) {
        float z = 1.35 - mod(travel, gap) + gap * float(i);
        float near = eye / max(nearest, z), far = eye / max(.1, z + lamp);
        if (p.x <= .75 * near && p.y >= -.866 * near && p.y <= -.866 * far) return true;
        if (p.x <= .62 * near && p.y >= road * far && p.y <= road * near) return true;
        if (p.x >= .98 * far && p.x <= .98 * near && p.y >= 0. && p.y <= .38 * near) return true;
      }
      return false;
    }

    vec4 ribs(vec4 c, vec2 p) {
      vec3 shade = linear(mix(asphalt, vec3(82., 104., 124.) / 255., pale));
      float strength = mix(.333, .188, pale);
      for (int i = 0; i < 14; i++) {
        float z = .9 - mod(travel, 1.) + float(i);
        if (z < nearest) continue;
        float k = eye / z;
        vec2 q = p / k;
        if (q.y > road) continue;
        float r = length(q);
        if (r < .9 || r > 1.06) continue;
        float d = abs(r - 1.) / max(.1, length(vec2(q.x / r * scale.y / scale.x, q.y / r)));
        float near = min(1., k * 1.4), unit = k * scale.y;
        c = over(c, shade, near * coverage(.0175 - d, unit) * strength);
        c = over(c, vec3(1.), near * coverage(.0015 - d, unit) * .118);
      }
      return c;
    }

    void main() {
      vec2 p = (vec2(gl_FragCoord.x, size.y - gl_FragCoord.y) - center) / scale;
      vec4 c = ribs(wall(p, lamps(p)), p);
      gl_FragColor = vec4(display(clamp(c.rgb + linear(tint) * (1. - c.a), 0., 1.)), 1.);
    }`;

  const maxPixels = 1.6e6; // enough for a phone, and light work for an old one

  // start draws behind the element that marks the vanishing point. It returns
  // a function that sets the look, or null without WebGL.
  window.startTunnel = (canvas, focus) => {
    const gl = canvas.getContext("webgl", { alpha: false, antialias: false, depth: false, powerPreference: "low-power" });
    if (!gl) return null;
    const program = gl.createProgram();
    for (const [type, source] of [[gl.VERTEX_SHADER, vertex], [gl.FRAGMENT_SHADER, fragment]]) {
      const shader = gl.createShader(type);
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      gl.attachShader(program, shader);
    }
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) return null;
    gl.useProgram(program);
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW);
    const at = gl.getAttribLocation(program, "at");
    gl.enableVertexAttribArray(at);
    gl.vertexAttribPointer(at, 2, gl.FLOAT, false, 0, 0);
    const uniform = (name) => gl.getUniformLocation(program, name);
    const [size, center, scale, travel, pale, tint] =
      ["size", "center", "scale", "travel", "pale", "tint"].map(uniform);

    const still = matchMedia("(prefers-reduced-motion: reduce)");
    const look = { speed: 0.52, tint: [1, 0.737, 0.384], light: false };
    let color = look.tint, speed = look.speed, distance = 0, last = 0, pending = 0, lost = false;

    function draw(now) {
      pending = 0;
      if (lost) return;
      const dt = last ? Math.min(0.08, (now - last) / 1000) : 0;
      last = now;
      const ease = still.matches ? 1 : 1 - Math.exp(-dt * 4);
      speed += (look.speed - speed) * ease;
      color = color.map((c, i) => c + (look.tint[i] - c) * ease);
      if (!still.matches) distance = (distance + speed * dt) % 4;

      const width = canvas.clientWidth, height = canvas.clientHeight;
      if (!width || !height) return;
      const ratio = Math.min(devicePixelRatio || 1, 2, Math.sqrt(maxPixels / (width * height)));
      const w = Math.max(1, Math.round(width * ratio)), h = Math.max(1, Math.round(height * ratio));
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
      }
      const box = focus.getBoundingClientRect();
      gl.viewport(0, 0, w, h);
      gl.uniform2f(size, w, h);
      gl.uniform2f(center, (box.left + box.width / 2) * ratio, (box.top + box.height / 2) * ratio);
      gl.uniform2f(scale, Math.max(w * 0.5, h * 0.37), Math.max(h * 0.5, w * 0.32));
      gl.uniform1f(travel, distance);
      gl.uniform1f(pale, look.light ? 1 : 0);
      gl.uniform3fv(tint, color);
      gl.drawArrays(gl.TRIANGLES, 0, 3);
      if (!still.matches) request();
    }

    // Browsers pause animation frames of a hidden page.
    function request() {
      if (!pending) pending = requestAnimationFrame(draw);
    }

    canvas.addEventListener("webglcontextlost", () => {
      lost = true;
      canvas.hidden = true; // the plain background of the page remains
    });
    addEventListener("resize", request);
    still.addListener(request);
    request();
    return (change) => {
      Object.assign(look, change);
      request();
    };
  };
})();
