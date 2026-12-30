<script setup lang="ts">
/**
 * Minimal 4-blade aperture prism mark for Fusion Photos.
 * Shares geometry 1:1 with web/public/favicon.svg and Android ic_brand_mark.
 */
defineProps<{
  size?: number
}>()
</script>

<template>
  <svg
    class="gp-logo"
    :style="size ? { width: `${size}px`, height: `${size}px` } : undefined"
    viewBox="0 0 64 64"
    aria-hidden="true"
  >
    <path
      d="M19.84,27.62 L9.76,17.53 A4.00,4.00 0 0,1 9.60,12.05 A30.00,30.00 0 0,1 40.90,3.35 A4.00,4.00 0 0,1 42.54,10.00 L24.93,27.62 A3.60,3.60 0 0,1 19.84,27.62 Z"
      fill="#FBBC04"
    />
    <path
      d="M36.38,19.84 L46.47,9.76 A4.00,4.00 0 0,1 51.95,9.60 A30.00,30.00 0 0,1 60.65,40.90 A4.00,4.00 0 0,1 54.00,42.54 L36.38,24.93 A3.60,3.60 0 0,1 36.38,19.84 Z"
      fill="#EA4335"
    />
    <path
      d="M44.16,36.38 L54.24,46.47 A4.00,4.00 0 0,1 54.40,51.95 A30.00,30.00 0 0,1 23.10,60.65 A4.00,4.00 0 0,1 21.46,54.00 L39.07,36.38 A3.60,3.60 0 0,1 44.16,36.38 Z"
      fill="#4285F4"
    />
    <path
      d="M27.62,44.16 L17.53,54.24 A4.00,4.00 0 0,1 12.05,54.40 A30.00,30.00 0 0,1 3.35,23.10 A4.00,4.00 0 0,1 10.00,21.46 L27.62,39.07 A3.60,3.60 0 0,1 27.62,44.16 Z"
      fill="#34A853"
    />
  </svg>
</template>
