import http from 'k6/http';
import { check } from 'k6';

const playlistURL = __ENV.PLAYLIST_URL;
export const options = {
  vus: Number(__ENV.VUS || 25),
  duration: __ENV.DURATION || '30s',
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<500'],
  },
};

export default function () {
  if (!playlistURL) {
    throw new Error('Set PLAYLIST_URL to a READY video playlist before running this scenario.');
  }
  const playlist = http.get(playlistURL);
  check(playlist, { 'playlist served': (r) => r.status === 200 && r.body.includes('#EXTM3U') });
  if (playlist.status !== 200) return;

  const segmentName = playlist.body.split('\n').find((line) => line && !line.startsWith('#'));
  if (!segmentName) return;
  const segmentURL = new URL(segmentName, playlistURL).toString();
  const segment = http.get(segmentURL);
  check(segment, { 'HLS segment served': (r) => r.status === 200 && r.body.length > 0 });
}
