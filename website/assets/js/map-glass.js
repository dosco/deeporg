// The cloud is a warped ellipsoid. In camera space its front and back are
// z = +/-sqrt(field). Both the map and the renderer use its zero contour.
const extent = 1.22;
const { sin, cos, sqrt, exp } = Math;

export function cloud(time) {
  const turn = time * .045 - .44;
  const c = cos(turn), s = sin(turn);
  const ripple = time * .12;

  // Add three traveling waves to the resting silhouette. Expand sin(nθ+φ)
  // into its components once per frame. Together the waves move a point by
  // at most 4.5% of the nominal radius over 23, 19 and 16 second cycles.
  const phase = time * 2*Math.PI;
  const c2 = -.017 + .021*sin(phase/23), s2 = -.03 + .021*cos(phase/23);
  const c3 = -.075 - .015*sin(phase/19), s3 = -.015 + .015*cos(phase/19);
  const c4 = .009*sin(phase/16), s4 = .035 + .009*cos(phase/16);

  // Input is the unit direction. The glass normals, rim and map boundary
  // all use this exact contour at the same instant.
  function radius(x, y) {
    const u = x*x-y*y, v = 2*x*y;
    return 1 + c2*u + s2*v + c3*(u*x-v*y) + s3*(u*y+v*x)
      + c4*(u*u-v*v) + s4*2*u*v;
  }

  function field(x, y) {
    const r = sqrt(x*x+y*y);
    const edge = r ? radius(x/r,y/r) : 1;
    const u = c*x + s*y, v = c*y - s*x;
    const fold = sin(4.6*v + 1.22*sin(3.1*u+.5) + ripple);
    const depth = 1 + .21*cos(3.7*u+.32)*sin(3.2*v+.5)
      + .09*cos(2.5*u+3.6*v-ripple) - .055*sin(4*u-2*v+.5);
    return (1 - r*r/(edge*edge)) * depth * (1 + .34*fold + .13*cos(5.6*u-2.7*v-ripple));
  }
  return { field, radius };
}

// Precompute a sphere map. The two broad light sources and narrow strips
// travel across the folds as the surface normals turn towards the viewer.
const size = 288;
function studio() {
  const light = new ImageData(size, size);
  const band = d => exp(-d*d);
  for (let j = 0; j < size; j++) {
    for (let i = 0; i < size; i++) {
      const x = (2*i+1)/size-1, y = (2*j+1)/size-1;
      const r = sqrt(x*x+y*y);
      // Smoked glass reflects a soft, nearly neutral light head-on.
      // The colored strips only catch the surface at grazing angles.
      const arch = y+.57+.35*x+.47*x*x;
      const softbox = band((y+.39+.23*x)/.32) * band((x+.31)/.58);
      const strip = (band(arch/.085) + 1.65*band((arch+.02)/.019)) * band((x+.19)/.4);
      const lower = band((y-.54-.13*x+.52*x*x)/.052) * band((x+.24)/.44);
      const silver = 18*softbox + 11*strip + 8*lower;
      const edge = band((r-.75)/.145) + .55*band((r-.84)/.038);
      const teal = edge * band((x+.60+.36*y)/.52);
      const violet = edge * band((x-.59+.39*y)/.55);
      const rim = 38*band((r-.93)/.043);
      const p = 4*(j*size+i);
      light.data[p]   = 10 + .68*silver + 14*teal + 37*violet + rim;
      light.data[p+1] = 19 + silver + 44*teal + 37*violet + rim;
      light.data[p+2] = 31 + 1.23*silver + 50*teal + 61*violet + 1.1*rim;
      light.data[p+3] = 255;
    }
  }
  return light;
}

// Interpolate the sphere-map coordinates on the GPU. Sampling again along
// the bent light path adds a second, displaced reflection inside the glass.
function hardware(texture, light, gridSize) {
  const gl = texture.getContext('webgl2', { alpha:false, antialias:false });
  if (!gl) return;
  const program = gl.createProgram();
  function shader(type, source) {
    const part = gl.createShader(type);
    gl.shaderSource(part,'#version 300 es\n' + source);
    gl.compileShader(part);
    gl.attachShader(program,part);
    gl.deleteShader(part);
  }
  shader(gl.VERTEX_SHADER, `
    out vec2 pos;
    void main() {
      pos = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
      gl_Position = vec4(2.0*pos-1.0,0,1);
      pos.y = 1.0-pos.y;
    }`);
  shader(gl.FRAGMENT_SHADER, `
    precision highp float;
    in vec2 pos;
    out vec4 color;
    uniform sampler2D normals;
    uniform sampler2D studio;
    void main() {
      vec2 uv = texture(normals, pos).xy;
      vec2 bend = uv-pos;
      vec2 refracted = bend*1.45 + uv;
      vec3 front = texture(studio,uv).rgb;
      vec3 inner = vec3(texture(studio,refracted-.036*bend).r,
                        texture(studio,refracted).g,
                        texture(studio,refracted+.036*bend).b);
      float depth = 1.0-smoothstep(.33,.49,length(uv-.5));
      // Trace the turning normals like topographic contours. Screen-space
      // derivatives keep the lines fine and fade them where folds converge.
      float slope = length(uv-.5)*2.0;
      float level = 12.0*slope + 1.7*length(bend);
      float width = max(fwidth(level),.002);
      float distanceToLine = abs(fract(level+.5)-.5);
      float line = (1.0-smoothstep(0.0,width*.92,distanceToLine))
                 * (1.0-smoothstep(.18,.52,width));
      vec3 ink = mix(vec3(.37,.74,.84),vec3(.68,.71,1.0),pos.x);
      color = vec4(front + inner*depth*.14 + ink*line*.095, 1.0);
    }`);
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program,gl.LINK_STATUS)) return;
  gl.useProgram(program);
  function sampler(unit, name) {
    gl.activeTexture(gl.TEXTURE0 + unit);
    gl.bindTexture(gl.TEXTURE_2D, gl.createTexture());
    gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_MIN_FILTER,gl.LINEAR);
    gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_S,gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_T,gl.CLAMP_TO_EDGE);
    gl.uniform1i(gl.getUniformLocation(program,name),unit);
  }
  sampler(0,'studio');
  gl.texImage2D(gl.TEXTURE_2D,0,gl.RGBA,gl.RGBA,gl.UNSIGNED_BYTE,light);
  sampler(1,'normals');
  gl.texImage2D(gl.TEXTURE_2D,0,gl.RG16F,gridSize,gridSize,0,gl.RG,gl.FLOAT,null);
  return (coords, width) => {
    if (gl.isContextLost()) return false;
    if (texture.width !== width || texture.height !== width) {
      texture.width = texture.height = width;
      gl.viewport(0,0,width,width);
    }
    gl.texSubImage2D(gl.TEXTURE_2D,0,0,0,gridSize,gridSize,gl.RG,gl.FLOAT,coords);
    gl.drawArrays(gl.TRIANGLES,0,3);
    return true;
  };
}

// Browsers without WebGL can use the same coordinates and lighting at
// the lattice resolution. No per-pixel scene evaluation is needed.
function software(texture, light, gridSize) {
  const ctx = texture.getContext('2d');
  texture.width = texture.height = gridSize;
  const image = ctx.createImageData(gridSize,gridSize);
  const pixels = new Uint32Array(image.data.buffer);
  const lights = new Uint32Array(light.data.buffer);
  return coords => {
    for (let i = 0; i < pixels.length; i++) {
      const x = Math.floor(coords[i*2]*size), y = Math.floor(coords[i*2+1]*size);
      pixels[i] = lights[y*size+x];
    }
    ctx.putImageData(image,0,0);
    return true;
  };
}

export function glassRenderer() {
  const light = studio();
  let texture = document.createElement('canvas');
  const resolution = 96;
  let render = hardware(texture,light,resolution);
  const steps = render ? resolution : 160;
  const stride = steps+2;
  const field = new Float32Array(stride*stride);
  const coords = new Float32Array(steps*steps*2);
  const spacing = 2*extent/steps;

  return function paint(target, fieldAt, x, y, rx, ry, dpr) {
    for (let j = 0; j < stride; j++) {
      for (let i = 0; i < stride; i++) {
        field[j*stride+i] = fieldAt((i-.5)*spacing-extent, (j-.5)*spacing-extent);
      }
    }
    // Central differences give the normal to z² = field(x,y). Project the
    // normal into the lighting texture, retaining detail at grazing angles.
    for (let j = 0; j < steps; j++) {
      for (let i = 0; i < steps; i++) {
        const p = (j+1)*stride+i+1, offset = 2*(j*steps+i);
        const nx = field[p-1] - field[p+1];
        const ny = field[p-stride] - field[p+stride];
        const nz = 4*spacing*sqrt(Math.max(0,field[p]));
        const length = sqrt(nx*nx + ny*ny + nz*nz);
        const scale = .499 / sqrt(length*(length+nz));
        coords[offset] = .5 + nx*scale;
        coords[offset+1] = .5 + ny*scale;
      }
    }
    const width = Math.min(1024, Math.ceil(2*extent*Math.max(rx,ry)*dpr));
    if (!render?.(coords,width)) {
      texture = document.createElement('canvas');
      render = software(texture,light,steps);
      render(coords);
    }
    target.globalAlpha = .94;
    target.drawImage(texture, x-rx*extent, y-ry*extent, rx*extent*2, ry*extent*2);
    target.globalAlpha = 1;
  };
}
