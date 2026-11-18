@group(0) @binding(0) var source: texture_2d<f32>;
@group(0) @binding(1) var sourceSampler: sampler;
struct Adjustments {
    color: vec4<f32>, // exposure (EV), contrast, saturation, mirror
    blurRadius: f32,
    swirlRadians: f32,
    texel: vec2<f32>,
    center: vec2<f32>,
};
@group(1) @binding(0) var<uniform> settings: Adjustments;

struct Vertex { @builtin(position) pos: vec4<f32>, @location(0) uv: vec2<f32> };

@vertex fn vs_main(@builtin(vertex_index) i: u32) -> Vertex {
    let positions = array<vec2<f32>, 3>(vec2(-1.0, 1.0), vec2(3.0, 1.0), vec2(-1.0, -3.0));
    let coords = array<vec2<f32>, 3>(vec2(0.0, 0.0), vec2(2.0, 0.0), vec2(0.0, 2.0));
    var v: Vertex;
    v.pos = vec4(positions[i], 0.0, 1.0);
    v.uv = coords[i];
    return v;
}

fn swirl(uv: vec2<f32>) -> vec2<f32> {
    if (settings.swirlRadians == 0.0) { return uv; }
    // Rotate in source pixels so the affected region stays circular.
    let center = vec2(mix(settings.center.x, 1.0 - settings.center.x, settings.color.w), settings.center.y);
    let offset = (uv - center) / settings.texel;
    let radius = 0.5 / max(settings.texel.x, settings.texel.y);
    let falloff = max(0.0, 1.0 - length(offset) / radius);
    let angle = settings.swirlRadians * falloff * falloff;
    let c = cos(angle);
    let s = sin(angle);
    let rotated = vec2(c * offset.x - s * offset.y, s * offset.x + c * offset.y);
    return center + rotated * settings.texel;
}

// Five binomial weights centered on zero: 1, 4, 6, 4, 1.
fn blurWeight(offset: i32) -> f32 {
    if (offset == 0) { return 6.0; }
    if (abs(offset) == 1) { return 4.0; }
    return 1.0;
}

fn blurredSample(uv: vec2<f32>) -> vec3<f32> {
    if (settings.blurRadius == 0.0) {
        return textureSampleLevel(source, sourceSampler, uv, 0.0).rgb;
    }
    // The outer product of this binomial kernel sums to 256.
    let stepUV = settings.texel * (0.5 * settings.blurRadius);
    var sum = vec3(0.0);
    for (var y = -2; y <= 2; y++) {
        for (var x = -2; x <= 2; x++) {
            let delta = vec2(f32(x), f32(y)) * stepUV;
            sum += textureSampleLevel(source, sourceSampler, uv + delta, 0.0).rgb * (blurWeight(x) * blurWeight(y));
        }
    }
    return sum / 256.0;
}

@fragment fn fs_main(in: Vertex) -> @location(0) vec4<f32> {
    let grade = settings.color;
    let uv = vec2(mix(in.uv.x, 1.0 - in.uv.x, grade.w), in.uv.y);
    let rgb = max(blurredSample(swirl(uv)), vec3(1e-12));
    let linear = pow(rgb, vec3(2.2)) * exp2(grade.x);
    let exposed = pow(linear, vec3(1.0 / 2.2));
    let luma = dot(exposed, vec3(0.2126, 0.7152, 0.0722));
    let saturated = mix(vec3(luma), exposed, grade.z);
    return vec4(clamp((saturated - 0.5) * grade.y + 0.5, vec3(0.0), vec3(1.0)), 1.0);
}
