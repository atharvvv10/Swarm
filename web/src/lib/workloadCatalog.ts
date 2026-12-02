import { Binary, Image, Orbit } from 'lucide-react'

export const WORKLOADS = {
  mandelbrot: {
    title: 'Mandelbrot fractal',
    description: 'Render a fractal by sharing its tiles across devices.',
    icon: Orbit,
  },
  montecarlo: {
    title: 'Monte Carlo π',
    description: 'Estimate π by sampling points in parallel.',
    icon: Binary,
  },
  'batch-image': {
    title: 'Batch image filters',
    description: 'Apply a filter to a sample image or your own photo.',
    icon: Image,
  },
}

export type WorkloadID = keyof typeof WORKLOADS
export const WORKLOAD_IDS = Object.keys(WORKLOADS) as WorkloadID[]
