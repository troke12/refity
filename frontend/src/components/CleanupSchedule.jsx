import { useState, useEffect } from 'react';
import { maintenanceAPI } from '../services/api';
import { formatDate } from '../utils/formatDate';

const FREQUENCIES = [
  { days: 0, label: 'Off' },
  { days: 1, label: 'Every day' },
  { days: 7, label: 'Every week' },
  { days: 30, label: 'Every 30 days' },
];

const timeOf = (iso) => {
  const d = new Date(iso);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
};

// The next moment the browser's clock shows this time.
const nextOccurrence = (time) => {
  const [hours, minutes] = time.split(':').map(Number);
  const d = new Date();
  d.setHours(hours, minutes, 0, 0);
  if (d <= new Date()) d.setDate(d.getDate() + 1);
  return d;
};

function CleanupSchedule() {
  const [saved, setSaved] = useState(null);
  const [days, setDays] = useState(0);
  const [time, setTime] = useState('03:00');
  const [untagged, setUntagged] = useState(false);
  const [message, setMessage] = useState(null);
  const [isSaving, setIsSaving] = useState(false);

  const apply = (schedule) => {
    setSaved(schedule);
    setDays(schedule.interval_days);
    setUntagged(schedule.untagged);
    if (schedule.next_run_at) setTime(timeOf(schedule.next_run_at));
  };

  useEffect(() => {
    maintenanceAPI.gcSchedule().then(apply)
      .catch(() => setMessage({ error: true, text: 'Could not load the schedule.' }));
  }, []);

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setMessage(null);
    try {
      apply(await maintenanceAPI.saveGCSchedule({
        interval_days: days,
        untagged,
        ...(days > 0 && { next_run_at: nextOccurrence(time).toISOString() }),
      }));
      setMessage({ text: 'Schedule saved.' });
    } catch (err) {
      setMessage({ error: true, text: err.response?.data?.errors?.[0]?.message || err.message });
    } finally {
      setIsSaving(false);
    }
  };

  const known = FREQUENCIES.some((f) => f.days === days);

  return (
    <form onSubmit={save} className="border-top mt-4 pt-3">
      <h6>Automatic cleanup</h6>
      <p className="text-muted small">Follows the tag rules above and deletes without a preview.</p>
      <div className="d-flex flex-wrap align-items-end gap-3">
        <div>
          <label htmlFor="gc-days" className="form-label small mb-1">Run</label>
          <select id="gc-days" className="form-select" value={days} disabled={!saved} onChange={(e) => setDays(Number(e.target.value))}>
            {FREQUENCIES.map((f) => <option key={f.days} value={f.days}>{f.label}</option>)}
            {!known && <option value={days}>Every {days} days</option>}
          </select>
        </div>
        {days > 0 && (
          <>
            <div>
              <label htmlFor="gc-time" className="form-label small mb-1">At (your time)</label>
              <input id="gc-time" type="time" required className="form-control" value={time} onChange={(e) => setTime(e.target.value)} />
            </div>
            <div className="form-check mb-2">
              <input id="gc-schedule-untagged" type="checkbox" className="form-check-input" checked={untagged} onChange={(e) => setUntagged(e.target.checked)} />
              <label htmlFor="gc-schedule-untagged" className="form-check-label">Also delete untagged images</label>
            </div>
          </>
        )}
        <button type="submit" className="btn btn-primary" disabled={!saved || isSaving}>Save schedule</button>
      </div>
      <div aria-live="polite" className="mt-2 small">
        {message && <span className={message.error ? 'text-danger' : 'text-success'}>{message.text} </span>}
        {saved?.next_run_at && <span className="text-muted">Next run: {formatDate(saved.next_run_at)}</span>}
      </div>
    </form>
  );
}

export default CleanupSchedule;
