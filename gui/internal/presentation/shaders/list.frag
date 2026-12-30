#version 450
layout(location = 0) in vec4 fragColor;
layout(location = 1) in vec4 fragClip;
layout(location = 2) in vec4 fragBounds;
layout(location = 3) in vec4 fragRadii;
layout(location = 4) in vec3 fragAtlas;
layout(location = 5) flat in float fragKind;
layout(location = 6) flat in vec4 fragWidths;
layout(location = 7) flat in vec4 fragSideTop;
layout(location = 8) flat in vec4 fragSideRight;
layout(location = 9) flat in vec4 fragSideBottom;
layout(location = 10) flat in vec4 fragSideLeft;
layout(location = 11) flat in vec4 fragShape;
layout(location = 12) flat in vec4 fragShadow;
// Set 0 holds the glyph atlas; set 1 holds the current image batch.
layout(set = 0, binding = 0) uniform sampler2DArray atlas;
// The overlay variant has no images.
#ifndef OVERLAY
layout(set = 1, binding = 0) uniform sampler2D imageTexture;
#endif
layout(location = 0) out vec4 outColor;
// Signed distance to a rounded rectangle with corner order TL/TR/BR/BL.
float roundedDistance(vec2 p, vec4 box, vec4 radii) {
    vec2 halfSize = box.zw * .5;
    vec2 center = box.xy + halfSize;
    float r = p.y < center.y ? (p.x < center.x ? radii.x : radii.y)
                              : (p.x < center.x ? radii.w : radii.z);
    r = clamp(r, 0.0, max(0.0, min(halfSize.x, halfSize.y)));
    vec2 d = abs(p - center) - halfSize + r;
    return length(max(d, 0.0)) + min(max(d.x, d.y), 0.0) - r;
}

float cover(float d) { return clamp(.5 - d, 0.0, 1.0); }

// Gaussian half-plane integral: Abramowitz/Stegun erf approximation. This
// signed-distance approximation also follows the curved rounded-box corners.
float gaussianCover(float d, float sigma) {
    if (sigma <= .01) return cover(d);
    float x = abs(d) / (sigma * 1.41421356);
    float t = 1.0 / (1.0 + .3275911 * x);
    float erfValue = 1.0 - (((((1.061405429 * t - 1.453152027) * t)
                         + 1.421413741) * t - .284496736) * t + .254829592) * t * exp(-x*x);
    return clamp(d < 0.0 ? .5 + .5*erfValue : .5 - .5*erfValue, 0.0, 1.0);
}

float toSRGB(float v) { return v <= .0031308 ? v * 12.92 : 1.055 * pow(v, 1.0 / 2.4) - .055; }

// Alpha that makes sRGB blending give the luminance of blending in linear light.
// under and text are linear luminances. A weight below 1 leans to the plain
// coverage; above 1 it thickens the edges. No and full coverage never change.
float textAlpha(float coverage, float text, float under, float weight) {
    float from = toSRGB(under), range = toSRGB(text) - from;
    float alpha = coverage;
    if (abs(range) > 1.0 / 255.0)
        alpha = clamp((toSRGB(mix(under, text, coverage)) - from) / range, 0.0, 1.0);
    alpha = mix(coverage, alpha, min(weight, 1.0));
    return alpha + max(weight - 1.0, 0.0) * alpha * (1.0 - alpha);
}

#ifndef OVERLAY
// Color of a video at uv. The texture has the Y plane, and U and V side by side
// under it, each half as wide and high. BT.709 with limited range.
vec3 videoColor(vec2 uv) {
    vec2 size = vec2(textureSize(imageTexture, 0));
    vec2 luma = vec2(size.x, size.y / 1.5), chroma = luma * .5;
    // Half a texel inside each plane: filtering must not reach the next one. The
    // chroma of a block sits on its left pixels, as in MPEG-2 and all since.
    vec2 at = clamp(uv * chroma + vec2(.25, 0.0), vec2(.5), chroma - .5) + vec2(0.0, luma.y);
    float y = texture(imageTexture, clamp(uv * luma, vec2(.5), luma - .5) / size).r;
    float cb = texture(imageTexture, at / size).r - 128.0 / 255.0;
    float cr = texture(imageTexture, (at + vec2(chroma.x, 0.0)) / size).r - 128.0 / 255.0;
    y = 1.164384 * (y - 16.0 / 255.0);
    return clamp(vec3(y + 1.792741 * cr, y - .213249 * cb - .532909 * cr, y + 2.112402 * cb), 0.0, 1.0);
}

// Premultiplied color of the picture of a group at a pixel, which stays in the
// part that was drawn.
vec4 groupColor(vec2 at) {
    return texture(imageTexture, clamp(at, fragSideTop.xy + .5, fragSideTop.zw - .5) / vec2(textureSize(imageTexture, 0)));
}

// The same, blurred in one direction by a Gaussian of that radius.
vec4 groupBlur(vec2 at, vec2 direction, float radius) {
    // Each sample is between two pixels, for both of them. Over 32, they spread.
    float gap = max(1.0, radius * 3.0 / 64.0);
    int count = int(ceil(radius * 1.5 / gap));
    vec4 sum = groupColor(at);
    float total = 1.0;
    for (int i = 1; i <= count; i++) {
        vec2 pair = vec2(float(2 * i - 1), float(2 * i)) * gap;
        vec2 weights = exp(-.5 * pair * pair / (radius * radius));
        float weight = weights.x + weights.y;
        float d = dot(pair, weights) / weight;
        sum += weight * (groupColor(at + d * direction) + groupColor(at - d * direction));
        total += 2.0 * weight;
    }
    return sum / total;
}
#endif

#ifdef OVERLAY
#define main listMain
#endif
void main() {
    vec2 p = gl_FragCoord.xy;
    if (any(lessThan(p, fragClip.xy)) || any(greaterThanEqual(p, fragClip.xy + fragClip.zw))) discard;
    if (fragKind > .5 && fragKind < 1.5) {
        float coverage = texture(atlas, fragAtlas).r;
#ifdef OVERLAY
        // An sRGB target blends in linear light: only the thickening is left.
        float thicker = max(fragSideTop.z - 1.0, 0.0);
        coverage += thicker * coverage * (1.0 - coverage);
#else
        if (fragSideTop.z > 0.0) coverage = textAlpha(coverage, fragSideTop.x, fragSideTop.y, fragSideTop.z);
#endif
        outColor = vec4(fragColor.rgb * fragColor.a * coverage, fragColor.a * coverage);
        return;
    }
    float coverage = cover(roundedDistance(p, fragBounds, fragRadii));
#ifndef OVERLAY
    if (fragKind > 5.5 && fragKind < 6.5) {
        // Uploaded texels are straight sRGB RGBA. Match other list colors:
        // premultiply after sampling and applying element opacity.
        vec4 texel = texture(imageTexture, fragAtlas.xy);
        float alpha = texel.a * fragColor.a * coverage;
        outColor = vec4(texel.rgb * alpha, alpha);
        return;
    }
    if (fragKind > 7.5) {
        vec4 texel = fragShadow.z > 0.0 ? groupBlur(fragAtlas.xy, fragShadow.xy, fragShadow.z) : groupColor(fragAtlas.xy);
        outColor = texel * fragColor.a * cover(roundedDistance(p, fragShape, vec4(0.0)));
        return;
    }
    if (fragKind > 6.5) {
        float alpha = fragColor.a * coverage;
        outColor = vec4(videoColor(fragAtlas.xy) * alpha, alpha);
        return;
    }
#endif
    vec4 color = fragColor;
    if (fragKind > 1.5 && fragKind < 3.5) {
        vec4 inner = fragBounds;
        vec4 outerRadii = fragRadii;
        if (fragKind < 2.5) {
            // Border radii belong to the outer edge; inner corners shrink by
            // their adjacent widths (CSS non-elliptical radius approximation).
            inner.xy += vec2(fragWidths.w, fragWidths.x);
            inner.zw -= vec2(fragWidths.w + fragWidths.y, fragWidths.x + fragWidths.z);
        } else {
            // Outline bounds already include outline width, and layout already
            // applied outline-offset to fragShape.
            outerRadii += vec4(max(fragWidths.x, fragWidths.w), max(fragWidths.x, fragWidths.y),
                               max(fragWidths.z, fragWidths.y), max(fragWidths.z, fragWidths.w));
            inner = fragShape;
            color = fragColor;
            coverage = cover(roundedDistance(p, fragBounds, outerRadii));
        }
        vec4 innerRadii = fragKind < 2.5 ? max(fragRadii - vec4(max(fragWidths.x, fragWidths.w),
            max(fragWidths.x, fragWidths.y), max(fragWidths.z, fragWidths.y), max(fragWidths.z, fragWidths.w)), 0.0) : fragRadii;
        float hole = inner.z > 0.0 && inner.w > 0.0 ? cover(roundedDistance(p, inner, innerRadii)) : 0.0;
        coverage *= 1.0 - hole;
        if (fragKind < 2.5) {
            // Split corners using each painted side's width. A zero-width
            // side must never contribute its default color at the corners.
            vec2 edge = p - fragBounds.xy;
            vec2 farEdge = fragBounds.zw - edge;
            float top = fragWidths.x > 0.0 ? edge.y / fragWidths.x : 1e20;
            float right = fragWidths.y > 0.0 ? farEdge.x / fragWidths.y : 1e20;
            float bottom = fragWidths.z > 0.0 ? farEdge.y / fragWidths.z : 1e20;
            float left = fragWidths.w > 0.0 ? edge.x / fragWidths.w : 1e20;
            float nearest = min(min(top, bottom), min(left, right));
            color = nearest == top ? fragSideTop : nearest == bottom ? fragSideBottom
                  : nearest == left ? fragSideLeft : fragSideRight;
        }
    } else if (fragKind > 3.5) {
        vec4 box = fragShape;
        if (fragKind < 4.5) {
            box.xy += fragShadow.xy - vec2(fragShadow.w);
            box.zw += vec2(2.0 * fragShadow.w);
            coverage = box.z > 0.0 && box.w > 0.0 ? gaussianCover(roundedDistance(p, box,
                max(fragRadii + vec4(fragShadow.w), 0.0)), max(.0, fragShadow.z * .5)) : 0.0;
        } else {
            // Inset shadow is the complement of a shifted, contracted box,
            // clipped to the original rounded box.
            box.xy += fragShadow.xy + vec2(fragShadow.w);
            box.zw -= vec2(2.0 * fragShadow.w);
            float hole = box.z > 0.0 && box.w > 0.0 ? gaussianCover(roundedDistance(p, box,
                max(fragRadii - vec4(fragShadow.w), 0.0)), max(.0, fragShadow.z * .5)) : 0.0;
            coverage = cover(roundedDistance(p, fragShape, fragRadii)) * (1.0 - hole);
        }
    }
    outColor = vec4(color.rgb * color.a * coverage, color.a * coverage);
}

#ifdef OVERLAY
#undef main
// The colors of CSS are sRGB: an sRGB target wants them linear.
float toLinear(float v) { return v <= .04045 ? v / 12.92 : pow((v + .055) / 1.055, 2.4); }

void main() {
    listMain();
    if (outColor.a <= 0.0) return;
    vec3 c = outColor.rgb / outColor.a;
    outColor.rgb = vec3(toLinear(c.r), toLinear(c.g), toLinear(c.b)) * outColor.a;
}
#endif
