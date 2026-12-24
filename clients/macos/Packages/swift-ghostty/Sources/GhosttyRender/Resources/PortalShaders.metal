#include <metal_stdlib>
using namespace metal;

// Render flags kept in sync with TerminalRenderFlags in MetalTerminalRenderer.swift
// and Rex 1.0.2-2521 Shaders.msl.
constant uint FLAG_AUTOMATIC_PADDING = 512u;
constant uint FLAG_NO_SELECTION = 1024u;

struct ViewportUniforms {
    float2 viewportSize;
    float time;
    uint flags;
};

struct ColorRectInstance {
    float4 rect;         // x, y, width, height (pixels)
    float4 color;        // linear RGBA
    float cornerRadius;
    float style;         // 0 = solid, 1 = curly underline, 2 = dotted, 3 = dashed, 4 = border
    float strokeWidth;
    float extra;
};

struct GlyphInstance {
    float4 rect;         // x, y, width, height (pixels)
    float4 uvRect;       // u0, v0, u1, v1
    float4 color;        // linear RGBA
    uint isColor;        // 0 = R8 coverage mask, 1 = BGRA8 color emoji
    uint pad0;
    uint pad1;
    uint pad2;
};

struct CursorTrailUniforms {
    float4 startRect;    // previous cursor rect (px)
    float4 endRect;      // current cursor rect (px)
    float4 color;        // RGBA glow/trail color
    float progress;      // 0..1 animation progress
    float intensity;     // 0..1 trail opacity
    float glowRadius;    // outer bloom radius in px
    float effectStyle;   // 0 = none, 1 = sweep, 2 = comet, 3 = glow
};

struct QuadOut {
    float4 position [[position]];
    float2 localPos;
    float2 size;
    float4 color;
    float cornerRadius;
    float style;
    float strokeWidth;
};

struct GlyphOut {
    float4 position [[position]];
    float2 uv;
    float4 color;
    uint isColor;
};

struct TrailOut {
    float4 position [[position]];
    float2 pixelPos;
};

static inline float2 toNDC(float2 px, float2 viewportSize) {
    float2 ndc = (px / viewportSize) * 2.0 - 1.0;
    ndc.y = -ndc.y;
    return ndc;
}

static inline float2 unitQuadCorner(uint vid) {
    constexpr float2 corners[6] = {
        float2(0.0, 0.0), float2(1.0, 0.0), float2(0.0, 1.0),
        float2(1.0, 0.0), float2(1.0, 1.0), float2(0.0, 1.0),
    };
    return corners[vid];
}

static inline float sdRoundedBox(float2 p, float2 halfSize, float radius) {
    float r = min(radius, min(halfSize.x, halfSize.y));
    float2 q = abs(p) - halfSize + r;
    return min(max(q.x, q.y), 0.0) + length(max(q, 0.0)) - r;
}

// ---------------------------------------------------------------------------
// Cell Backgrounds & Decorations / Cursor / Borders
// ---------------------------------------------------------------------------

vertex QuadOut portal_rect_vertex(
    uint vid [[vertex_id]],
    uint iid [[instance_id]],
    constant ViewportUniforms &vp [[buffer(0)]],
    const device ColorRectInstance *instances [[buffer(1)]]
) {
    ColorRectInstance inst = instances[iid];
    float2 corner = unitQuadCorner(vid);
    float2 origin = inst.rect.xy;
    float2 rectSize = inst.rect.zw;
    if ((vp.flags & FLAG_AUTOMATIC_PADDING) != 0u && inst.extra > 0.5 && inst.extra < 1.5) {
        origin = floor(origin);
    }
    if ((vp.flags & FLAG_NO_SELECTION) != 0u && inst.extra > 1.5) {
        rectSize = float2(0.0);
    }
    float2 px = origin + corner * rectSize;

    QuadOut out;
    out.position = float4(toNDC(px, vp.viewportSize), 0.0, 1.0);
    out.localPos = corner * rectSize;
    out.size = rectSize;
    out.color = inst.color;
    out.cornerRadius = inst.cornerRadius;
    out.style = inst.style;
    out.strokeWidth = inst.strokeWidth;
    return out;
}

fragment float4 portal_rect_fragment(QuadOut in [[stage_in]]) {
    float alpha = in.color.a;

    if (in.style < 0.5) {
        // Solid or rounded rectangle.
        if (in.cornerRadius > 0.0) {
            float2 halfSize = in.size * 0.5;
            float dist = sdRoundedBox(in.localPos - halfSize, halfSize, in.cornerRadius);
            alpha *= 1.0 - smoothstep(-0.75, 0.75, dist);
        }
    } else if (in.style < 1.5) {
        // Curly (undercurl) sinusoidal wave.
        float freq = 0.65;
        float amp = max(1.0, in.size.y * 0.34);
        float centerY = in.size.y * 0.5 + sin(in.localPos.x * freq) * amp;
        float d = abs(in.localPos.y - centerY) - max(0.6, in.strokeWidth * 0.5);
        alpha *= 1.0 - smoothstep(-0.5, 0.85, d);
    } else if (in.style < 2.5) {
        // Dotted underline.
        float cell = fmod(in.localPos.x, 4.0);
        alpha *= (cell < 2.0) ? 1.0 : 0.0;
    } else if (in.style < 3.5) {
        // Dashed underline.
        float cell = fmod(in.localPos.x, 8.0);
        alpha *= (cell < 5.0) ? 1.0 : 0.0;
    } else {
        // Rounded stroke border (active pane edge / hollow block cursor).
        float2 halfSize = in.size * 0.5;
        float dist = sdRoundedBox(in.localPos - halfSize, halfSize, in.cornerRadius);
        float sw = max(1.0, in.strokeWidth);
        float outer = 1.0 - smoothstep(-0.6, 0.6, dist);
        float inner = 1.0 - smoothstep(-0.6, 0.6, dist + sw);
        alpha *= saturate(outer - inner);
    }

    return float4(in.color.rgb * alpha, alpha);
}

// ---------------------------------------------------------------------------
// Text Glyphs (R8 Coverage Mask Atlas + BGRA8 Color Emoji Atlas)
// ---------------------------------------------------------------------------

vertex GlyphOut portal_text_vertex(
    uint vid [[vertex_id]],
    uint iid [[instance_id]],
    constant ViewportUniforms &vp [[buffer(0)]],
    const device GlyphInstance *instances [[buffer(1)]]
) {
    GlyphInstance inst = instances[iid];
    float2 corner = unitQuadCorner(vid);
    float2 px = inst.rect.xy + corner * inst.rect.zw;

    GlyphOut out;
    out.position = float4(toNDC(px, vp.viewportSize), 0.0, 1.0);
    out.uv = mix(inst.uvRect.xy, inst.uvRect.zw, corner);
    out.color = inst.color;
    out.isColor = inst.isColor;
    return out;
}

fragment float4 portal_text_fragment(
    GlyphOut in [[stage_in]],
    texture2d<float> maskAtlas [[texture(0)]],
    texture2d<float> colorAtlas [[texture(1)]],
    sampler atlasSampler [[sampler(0)]]
) {
    if (in.isColor != 0) {
        float4 sampleColor = colorAtlas.sample(atlasSampler, in.uv);
        return float4(sampleColor.rgb, sampleColor.a * in.color.a);
    }

    float coverage = maskAtlas.sample(atlasSampler, in.uv).r;
    // Slight contrast enhancement for crisp retina/non-retina text stems.
    float boosted = pow(saturate(coverage), 0.90);
    float alpha = boosted * in.color.a;
    return float4(in.color.rgb * alpha, alpha);
}

// ---------------------------------------------------------------------------
// Cursor Trail / Sweep / Comet / Glow Effect (clean-room Portal shader)
// ---------------------------------------------------------------------------

static inline float distanceToSegment(float2 p, float2 a, float2 b, thread float &tOut) {
    float2 ab = b - a;
    float denom = max(dot(ab, ab), 1e-4);
    tOut = saturate(dot(p - a, ab) / denom);
    float2 closest = a + ab * tOut;
    return length(p - closest);
}

vertex TrailOut portal_cursor_effect_vertex(
    uint vid [[vertex_id]],
    constant ViewportUniforms &vp [[buffer(0)]]
) {
    float2 corner = unitQuadCorner(vid);
    float2 px = corner * vp.viewportSize;
    TrailOut out;
    out.position = float4(toNDC(px, vp.viewportSize), 0.0, 1.0);
    out.pixelPos = px;
    return out;
}

fragment float4 portal_cursor_effect_fragment(
    TrailOut in [[stage_in]],
    constant CursorTrailUniforms &u [[buffer(0)]]
) {
    if (u.effectStyle < 0.5 || u.intensity <= 0.001) {
        return float4(0.0);
    }

    float2 startCenter = u.startRect.xy + u.startRect.zw * 0.5;
    float2 endCenter = u.endRect.xy + u.endRect.zw * 0.5;
    float2 halfEnd = max(u.endRect.zw * 0.5, float2(2.0));

    // Subtle ambient glow around current cursor.
    if (u.effectStyle > 2.5) {
        float dist = sdRoundedBox(in.pixelPos - endCenter, halfEnd, 3.0);
        float glow = exp(-max(dist, 0.0) / max(u.glowRadius, 1.0)) * 0.45 * u.intensity;
        return float4(u.color.rgb * glow, glow);
    }

    // Swept trail / comet between previous and current cursor position.
    float t = 0.0;
    float distToLine = distanceToSegment(in.pixelPos, startCenter, endCenter, t);
    float widthAtT = mix(max(1.5, u.startRect.w * 0.18), max(3.0, u.endRect.w * 0.52), t);
    if (u.effectStyle > 1.5) {
        // Comet mode: sharper tail taper and brighter head.
        widthAtT = mix(0.8, max(3.5, u.endRect.w * 0.55), t * t);
    }

    float core = 1.0 - smoothstep(0.0, widthAtT, distToLine);
    float fadeTail = smoothstep(0.0, 1.0, t);
    float animFade = (1.0 - smoothstep(0.0, 1.0, u.progress));

    // Soft bloom halo along the swept ribbon.
    float halo = exp(-distToLine / max(u.glowRadius, 2.0)) * 0.35;
    float alpha = saturate((core * 0.75 + halo) * fadeTail * animFade * u.intensity * u.color.a);

    // Subtle cool-to-warm chromatic shift toward the leading edge.
    float3 headTint = mix(u.color.rgb * float3(0.75, 0.85, 1.15), u.color.rgb, t);
    return float4(headTint * alpha, alpha);
}

// ---------------------------------------------------------------------------
// Image Quads (Kitty graphics placements)
// ---------------------------------------------------------------------------

struct ImageVertexOut {
    float4 position [[position]];
    float2 uv;
};

vertex ImageVertexOut portal_image_vertex(
    uint vid [[vertex_id]],
    constant ViewportUniforms &vp [[buffer(0)]],
    constant float4 &rect [[buffer(1)]],
    constant float4 &uvRect [[buffer(2)]]
) {
    float2 corner = unitQuadCorner(vid);
    float2 px = rect.xy + corner * rect.zw;
    ImageVertexOut out;
    out.position = float4(toNDC(px, vp.viewportSize), 0.0, 1.0);
    out.uv = mix(uvRect.xy, uvRect.zw, corner);
    return out;
}

fragment float4 portal_image_fragment(
    ImageVertexOut in [[stage_in]],
    texture2d<float> img [[texture(0)]],
    sampler s [[sampler(0)]]
) {
    return img.sample(s, in.uv);
}
