-- Idempotent core categories. UUIDs are fixed so local environments and tests
-- can reference them.
INSERT INTO discussion.categories (id, name, slug, description, color, border_color, parent_id)
VALUES
  ('0192f1a4-1111-7a00-8b00-000000000001', 'Teknologi', 'teknologi',
   'Perangkat lunak, infrastruktur, dan rekayasa sistem.', '#2563eb', '#1d4ed8', NULL),
  ('0192f1a4-1111-7a00-8b00-000000000002', 'Kuliah', 'kuliah',
   'Kehidupan kampus, tugas, dan pembelajaran.', '#7c3aed', '#6d28d9', NULL),
  ('0192f1a4-1111-7a00-8b00-000000000003', 'Karier', 'karier',
   'Pekerjaan, magang, dan pengembangan profesional.', '#059669', '#047857', NULL),
  ('0192f1a4-1111-7a00-8b00-000000000004', 'Sains', 'sains',
   'Sains dasar, terapan, dan metodologi penelitian.', '#d97706', '#b45309', NULL),
  ('0192f1a4-1111-7a00-8b00-000000000005', 'Budaya', 'budaya',
   'Bahasa, seni, sejarah, dan diskusi sosial.', '#db2777', '#be185d', NULL),
  ('0192f1a4-1111-7a00-8b00-000000000006', 'Umum', 'umum',
   'Topik lain yang tidak masuk kategori khusus.', '#475569', '#334155', NULL)
ON CONFLICT (slug) DO NOTHING;
