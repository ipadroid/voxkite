"""Generate a local macOS smoke dataset for TestParakeetQualityNative."""

import argparse
import hashlib
import json
from pathlib import Path
import subprocess


SAMPLES = {
    "en": ("Samantha", [
        ("word", "Calendar"),
        ("word", "Microphone"),
        ("short", "Save the document."),
        ("short", "Turn off the kitchen lights."),
        ("long", "Please move the planning meeting to Thursday afternoon and send the updated invitation to the whole team."),
    ]),
    "es": ("Mónica", [
        ("word", "Ventana"),
        ("word", "Calendario"),
        ("short", "Guarda el documento."),
        ("short", "Apaga la luz de la cocina."),
        ("long", "Cambia la reunión de planificación al jueves por la tarde y envía la nueva invitación a todo el equipo."),
    ]),
    "fr": ("Thomas", [
        ("word", "Calendrier"),
        ("word", "Microphone"),
        ("short", "Enregistre le document."),
        ("short", "Éteins la lumière de la cuisine."),
        ("long", "Déplace la réunion de préparation à jeudi après-midi et envoie la nouvelle invitation à toute l'équipe."),
    ]),
    "de": ("Anna", [
        ("word", "Kalender"),
        ("word", "Mikrofon"),
        ("short", "Speichere das Dokument."),
        ("short", "Schalte das Licht in der Küche aus."),
        ("long", "Verschiebe die Planungsbesprechung auf Donnerstag Nachmittag und schicke die neue Einladung an das ganze Team."),
    ]),
}


def build_dataset(output):
    output.mkdir(parents=True, exist_ok=False)
    samples = []
    for language, (voice, phrases) in SAMPLES.items():
        for index, (length, text) in enumerate(phrases, 1):
            sample_id = f"{language}-{index}"
            wav = output / f"{sample_id}.wav"
            aiff = wav.with_suffix(".aiff")
            subprocess.run(["say", "-v", voice, "-o", aiff, text], check=True, timeout=20)
            subprocess.run([
                "ffmpeg", "-v", "error", "-i", aiff, "-af", "apad=pad_dur=0.35",
                "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav,
            ], check=True, timeout=20)
            aiff.unlink()
            samples.append({
                "id": sample_id, "language": language, "length_group": length,
                "reference": text, "source": f"locally generated with macOS say ({voice})",
                "license": "local synthetic smoke fixture; audio is not distributed",
                "audio": wav.name, "sha256": hashlib.sha256(wav.read_bytes()).hexdigest(),
            })
    (output / "manifest.json").write_text(json.dumps({"version": 1, "samples": samples},
                                                     ensure_ascii=False, indent=2) + "\n")
    (output / "samples.jsonl").write_text("".join(json.dumps(sample, ensure_ascii=False) + "\n"
                                              for sample in samples))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    build_dataset(parser.parse_args().output)
