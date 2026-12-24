import { useState, useEffect } from 'react';
import { maintenanceAPI } from '../services/api';
import { formatDate } from '../utils/formatDate';
import { errorMessage } from '../utils/image';
import { Button } from './ui';
import { useFeedback } from './Feedback';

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
  const { toast } = useFeedback();
  const [saved, setSaved] = useState(null);
  const [days, setDays] = useState(0);
  const [time, setTime] = useState('03:00');
  const [untagged, setUntagged] = useState(false);
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const apply = (schedule) => {
    setSaved(schedule);
    setDays(schedule.interval_days);
    setUntagged(schedule.untagged);
    if (schedule.next_run_at) setTime(timeOf(schedule.next_run_at));
  };

  useEffect(() => {
    maintenanceAPI.gcSchedule().then(apply)
      .catch(() => setError('The schedule could not be loaded.'));
  }, []);

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      apply(await maintenanceAPI.saveGCSchedule({
        interval_days: days,
        untagged,
        ...(days > 0 && { next_run_at: nextOccurrence(time).toISOString() }),
      }));
      toast(days > 0 ? 'Schedule saved.' : 'Automatic cleanup is off.');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  const known = FREQUENCIES.some((f) => f.days === days);

  const isChanged = saved && (days !== saved.interval_days
    || (days > 0 && (untagged !== saved.untagged || time !== timeOf(saved.next_run_at))));

  return (
    <form onSubmit={save} className="settings">
      <h2>Schedule</h2>
      <p>A scheduled cleanup follows the rules and deletes without a preview.</p>
      <div className="field-row">
        <label className="field">
          <span>Run</span>
          <select className="input" value={days} disabled={!saved} onChange={(e) => setDays(Number(e.target.value))}>
            {FREQUENCIES.map((f) => <option key={f.days} value={f.days}>{f.label}</option>)}
            {!known && <option value={days}>Every {days} days</option>}
          </select>
        </label>
        {days > 0 && (
          <label className="field">
            <span>At, in your time</span>
            <input type="time" required className="input" value={time} onChange={(e) => setTime(e.target.value)} />
          </label>
        )}
      </div>
      {days > 0 && (
        <label className="checkbox">
          <input type="checkbox" checked={untagged} onChange={(e) => setUntagged(e.target.checked)} />
          <span>Also delete images without a tag</span>
        </label>
      )}
      {error && <small className="is-error" role="alert">{error}</small>}
      <div className="settings-foot">
        <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged}>Save schedule</Button>
        {saved?.next_run_at && <small>Next run {formatDate(saved.next_run_at)}</small>}
      </div>
    </form>
  );
}

export default CleanupSchedule;
