-- Permissions of the roles viewer and editor, set on the admin page "Phân quyền". A missing row means the default of
-- that permission (model.Permissions), so an empty table behaves exactly like before. Role admin always has everything
-- and is never stored here: nobody can lock every admin out.
CREATE TABLE IF NOT EXISTS role_permissions (
    role    TEXT    NOT NULL CHECK (role IN ('viewer', 'editor')),
    perm    TEXT    NOT NULL,
    allowed BOOLEAN NOT NULL,
    PRIMARY KEY (role, perm)
);
