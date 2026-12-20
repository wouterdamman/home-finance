// Sunrise and sunset from the NOAA solar calculator equations
// (https://gml.noaa.gov/grad/solcalc/calcdetails.html). No dependencies, no
// network: everything is computed on the device from a date and a location.

export interface Coords {
  lat: number
  lon: number
}

export interface SunTimes {
  sunrise: Date
  sunset: Date
}

// Centre of the Netherlands, used when the user gave no location.
export const FALLBACK_COORDS: Coords = { lat: 52.1, lon: 5.3 }

const RAD = Math.PI / 180
// Zenith for sunrise/sunset: 90 degrees plus atmospheric refraction and the
// solar disc radius.
const ZENITH = 90.833

function julianCentury(jd: number): number {
  return (jd - 2451545) / 36525
}

// Returns equation of time (minutes) and solar declination (radians) for a
// Julian century.
function solarParams(t: number): { eqTime: number; decl: number } {
  const l0 = (280.46646 + t * (36000.76983 + t * 0.0003032)) % 360
  const m = 357.52911 + t * (35999.05029 - 0.0001537 * t)
  const e = 0.016708634 - t * (0.000042037 + 0.0000001267 * t)
  const mr = m * RAD
  const c =
    Math.sin(mr) * (1.914602 - t * (0.004817 + 0.000014 * t)) +
    Math.sin(2 * mr) * (0.019993 - 0.000101 * t) +
    Math.sin(3 * mr) * 0.000289
  const trueLong = l0 + c
  const omega = 125.04 - 1934.136 * t
  const lambda = trueLong - 0.00569 - 0.00478 * Math.sin(omega * RAD)
  const seconds = 21.448 - t * (46.815 + t * (0.00059 - t * 0.001813))
  const eps0 = 23 + (26 + seconds / 60) / 60
  const eps = eps0 + 0.00256 * Math.cos(omega * RAD)
  const decl = Math.asin(Math.sin(eps * RAD) * Math.sin(lambda * RAD))
  const y = Math.tan((eps * RAD) / 2) ** 2
  const l0r = l0 * RAD
  const eqTime =
    4 *
    (1 / RAD) *
    (y * Math.sin(2 * l0r) -
      2 * e * Math.sin(mr) +
      4 * e * y * Math.sin(mr) * Math.cos(2 * l0r) -
      0.5 * y * y * Math.sin(4 * l0r) -
      1.25 * e * e * Math.sin(2 * mr))
  return { eqTime, decl }
}

// Sunrise and sunset instants for the calendar day (local Y/M/D of `date`) at
// the given location, or null when the sun does not rise or set that day
// (polar day or polar night).
export function sunTimes(date: Date, { lat, lon }: Coords): SunTimes | null {
  const dayStartUtc = Date.UTC(date.getFullYear(), date.getMonth(), date.getDate())
  const jdNoon = dayStartUtc / 86400000 + 2440587.5 + 0.5

  // Refine once: the solar parameters at the actual sunrise/sunset moment.
  const at = (minutesUtc: number, rising: boolean): number | null => {
    const t = julianCentury(jdNoon - 0.5 + minutesUtc / 1440)
    const { eqTime, decl } = solarParams(t)
    const cosHa =
      Math.cos(ZENITH * RAD) / (Math.cos(lat * RAD) * Math.cos(decl)) -
      Math.tan(lat * RAD) * Math.tan(decl)
    if (cosHa > 1 || cosHa < -1) return null
    const ha = Math.acos(cosHa) / RAD // degrees
    return 720 - 4 * (lon + (rising ? ha : -ha)) - eqTime
  }

  let rise = at(720 - 4 * lon, true)
  let set = at(720 - 4 * lon, false)
  if (rise === null || set === null) return null
  rise = at(rise, true)
  set = at(set, false)
  if (rise === null || set === null) return null

  return {
    sunrise: new Date(dayStartUtc + rise * 60000),
    sunset: new Date(dayStartUtc + set * 60000),
  }
}

export function roundCoord(v: number): number {
  return Math.round(v * 100) / 100
}
