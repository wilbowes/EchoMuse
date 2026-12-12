/* The wake-end DTW's inner loops: one template against the query.
 * Cost = 1 - dot of unit rows (32 bins, NEON on armv7: Go has no SIMD and
 * this was 217ms per wake on 15LE in Go, 2026-12-10), then subsequence DTW
 * with steps (1,1), (1,2), (2,1) and a free start; returns the query frame
 * where the template's last row is cheapest, and that row's cost in *cost.
 * c and d hold n*m floats. */
#include <math.h>
#if defined(__ARM_NEON) || defined(__ARM_NEON__)
#include <arm_neon.h>
#endif

#define EM_BINS 32

static float em_dot32(const float *a, const float *b) {
#if defined(__ARM_NEON) || defined(__ARM_NEON__)
	float32x4_t s0 = vmulq_f32(vld1q_f32(a), vld1q_f32(b));
	float32x4_t s1 = vmulq_f32(vld1q_f32(a + 4), vld1q_f32(b + 4));
	for (int k = 8; k < EM_BINS; k += 8) {
		s0 = vmlaq_f32(s0, vld1q_f32(a + k), vld1q_f32(b + k));
		s1 = vmlaq_f32(s1, vld1q_f32(a + k + 4), vld1q_f32(b + k + 4));
	}
	s0 = vaddq_f32(s0, s1);
	float32x2_t h = vadd_f32(vget_low_f32(s0), vget_high_f32(s0));
	return vget_lane_f32(vpadd_f32(h, h), 0);
#else
	float s = 0;
	for (int k = 0; k < EM_BINS; k++) s += a[k] * b[k];
	return s;
#endif
}

static int em_dtw_last(const float *t, int n, const float *q, int m, float *c, float *d, float *cost) {
	for (int i = 0; i < n; i++)
		for (int j = 0; j < m; j++)
			c[i * m + j] = 1.0f - em_dot32(t + i * EM_BINS, q + j * EM_BINS);
	for (int j = 0; j < m; j++) d[j] = c[j];
	for (int i = 1; i < n; i++) {
		float *di = d + i * m, *dp = d + (i - 1) * m;
		const float *ci = c + i * m, *cp = c + (i - 1) * m;
		di[0] = INFINITY;
		for (int j = 1; j < m; j++) {
			float best = dp[j - 1];
			if (j >= 2) { float v = dp[j - 2] + ci[j - 1]; if (v < best) best = v; }
			if (i >= 2) { float v = d[(i - 2) * m + j - 1] + cp[j]; if (v < best) best = v; }
			di[j] = best + ci[j];
		}
	}
	const float *last = d + (n - 1) * m;
	int at = 0;
	for (int j = 1; j < m; j++) if (last[j] < last[at]) at = j;
	*cost = last[at];
	return at;
}
